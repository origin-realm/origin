"""Exercise the native catchment CLI and leave a portable handoff to inspect."""

import argparse
from contextlib import contextmanager, ExitStack
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import sys


class CheckFailed(Exception):
    pass


def require(condition, message):
    if not condition:
        raise CheckFailed(message)


def local_mode(path):
    info = path.lstat()
    require(
        not stat.S_ISLNK(info.st_mode)
        and not (getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT),
        f"links and reparse points are not supported: {path}",
    )
    return info.st_mode


def check_path(path):
    require(
        path.is_absolute() and ".." not in path.parts and not path.anchor.startswith("//")
        and not path.anchor.startswith("\\\\"),
        f"expected a clean absolute local path: {path}",
    )
    for parent in reversed(path.parents):
        require(stat.S_ISDIR(local_mode(parent)), f"not a directory: {parent}")


def create_workspace(binary, work):
    check_path(binary)
    require(stat.S_ISREG(local_mode(binary)), f"not a CLI file: {binary}")
    if os.name == "nt":
        require(binary.suffix.lower() == ".exe" and binary.name.lower() != "origin.exe",
                "--bin must be the standalone origin-world or ORIGIN-cli executable, not ORIGIN.exe")

    check_path(work)
    script = Path(__file__).resolve()
    checkout = script.parent.parent
    # A complete source archive has the same layout without a .git entry.
    if (checkout / ".git").exists() or (
        script.parent.name == "scripts"
        and (checkout / "go.mod").is_file()
        and (checkout / "cmd" / "origin-world" / "main.go").is_file()
    ):
        parent = work.parent.resolve()
        require(checkout != parent and checkout not in parent.parents,
                "--work must be outside the source checkout")
    # mkdir without exist_ok or parents refuses even a preexisting empty directory.
    work.mkdir()


def snapshot(root):
    """Capture names and exact bytes, including the native commit markers."""
    require(stat.S_ISDIR(local_mode(root)), f"not a directory: {root}")
    contents = {}
    for child in sorted(root.iterdir()):
        mode = local_mode(child)
        if stat.S_ISDIR(mode):
            contents[child.name] = snapshot(child)
        else:
            require(stat.S_ISREG(mode), f"not a regular file: {child}")
            contents[child.name] = child.read_bytes()
    return contents


@contextmanager
def detached_recipient(source, bundle, recipient):
    """Copy the handoff, then make both original paths unavailable."""
    shutil.copytree(bundle, recipient)
    work = recipient.parent.resolve()
    with ExitStack() as restore:
        for original in (source, bundle.parent):
            parked = work / (original.name + "-parked")
            require(original.resolve() == work / original.name and not os.path.lexists(parked),
                    f"cannot isolate inside the new workspace: {original}")
            original.rename(parked)
            restore.callback(parked.rename, original)
        yield recipient / "histories"


class CatchmentCLI:
    def __init__(self, binary, work):
        self.binary = binary
        self.work = work
        # No inherited ORIGIN, home, model, proxy, or credential variables.
        self.env = {key: os.environ[key] for key in ("SystemRoot", "WINDIR") if key in os.environ}
        temp = work / "temp"
        temp.mkdir()
        self.env.update({key: str(temp) for key in ("TMPDIR", "TEMP", "TMP")})

    def call(self, operation, root, history, *flags):
        label = f"{operation} {history}"
        result = subprocess.run(
            [str(self.binary), "--json", operation, "--world", "catchment",
             "--root", str(root), "--history", history, *flags],
            cwd=self.work, env=self.env, stdin=subprocess.DEVNULL,
            capture_output=True, encoding="utf-8", timeout=30,
            creationflags=subprocess.CREATE_NO_WINDOW if os.name == "nt" else 0,
        )
        require(result.returncode == 0, f"{label} exited {result.returncode}: "
                f"{result.stderr.strip() or result.stdout.strip()}")
        try:
            rows = [json.loads(line) for line in result.stdout.splitlines()]
        except ValueError as err:
            raise CheckFailed(f"{label}: invalid JSON output") from err
        require(rows and all(isinstance(row, dict) and row.get("ok") is True for row in rows),
                f"{label}: expected successful JSON rows")
        return rows[-1]

    def reach(self, operation, root, history, expected_history, step, *flags):
        end = self.call(operation, root, history, *flags, "--to", str(step))
        expect_fields(end, type="end", world="catchment", history=expected_history,
                      step=step, reason="reached")

    def show(self, root, history, head, *flags, step=None):
        # Built-in worlds verify natively in show; the separate verify verb
        # requires an explicitly selected local task-v1 rule.
        row = self.call("show", root, history, *flags)
        expect_fields(row, type="view", world="catchment", history=history,
                      head=head, step=head if step is None else step, verified=True)
        require(isinstance(row["digest"], str) and re.fullmatch(r"sha256:[0-9a-f]{64}", row["digest"]),
                f"{history}: expected a native history digest")
        return row


def expect_fields(row, **wanted):
    for key, value in wanted.items():
        got = row.get(key)
        require(type(got) is type(value) and got == value, f"{key}: expected {value!r}, got {got!r}")


def prove_choice(control, learner):
    plain, taught = control["state"], learner["state"]
    expect_fields(plain, choice="collect", outcome="denied", policy="adaptive")
    expect_fields(taught, choice="rest", outcome="granted", policy="adaptive",
                  handoff_changed_choice=True, profile=plain["profile"])
    actions = []
    for row in (control, learner):
        events = row["events"]
        require(len(events) == 7, f'{row["history"]}: expected seven native actions')
        for step, event in enumerate(events, 1):
            expect_fields(event, kind="step", step=step, payload={})
        actions.append(row["state"]["receipt"]["memory"]["experiment"]["actions"])
    plain_actions, taught_actions = actions
    require(len(plain_actions) == len(taught_actions) == 7 and plain_actions[:6] == taught_actions[:6],
            "expected the same six actions before the seventh decision")
    percept = plain_actions[6]["percept"]
    require(percept and percept == taught_actions[6]["percept"], "step-7 percept changed")
    expect_fields(plain_actions[6], choice="collect", outcome="denied")
    expect_fields(taught_actions[6], choice="rest", outcome="granted", baseline_choice="collect")


def check_backend(binary, work):
    create_workspace(binary, work)
    cli = CatchmentCLI(binary, work)
    source = work / "source"
    source_books = source / "catchment"

    cli.reach("run", source, "main", "main", 3)
    first = cli.show(source, "main", 3)
    cli.reach("run", source, "main", "main", 16)
    main = cli.show(source, "main", 16, "--at", "3", step=3)
    require(first["state"] == main["state"] and first["events"] == main["events"]
            and first["digest"] != main["digest"], "restarted main did not retain step 3 and advance")
    original_source = snapshot(source)
    original_books = original_source["catchment"]

    cli.reach("fork", source, "main", "donor", 16, "--at", "0", "--name", "donor",
              "--change", '{"policy":"baseline"}')
    donor = cli.show(source, "donor", 16, "--from", "1", "--to", "16")
    expect_fields(donor["state"], policy="baseline", profile=main["state"]["profile"])
    require(any(event["details"]["choice"] == "collect" and event["details"]["outcome"] == "denied"
                for event in donor["events"]), "donor had no witnessed refusal")
    donor_before = snapshot(source_books / "donor")
    cli.reach("fork", source, "main", "learner", 7, "--at", "0", "--name", "learner",
              "--lesson-from", "donor", "--lesson-digest", donor["digest"])
    window = ("--at", "7", "--from", "1", "--to", "7")
    control = cli.show(source, "main", 16, *window, step=7)
    learner = cli.show(source, "learner", 7, *window)
    prove_choice(control, learner)
    birth = cli.show(source, "learner", 7, "--at", "0", step=0)["events"][-1]
    expect_fields(birth, kind="fork", step=0, parent="main", lesson_source_root=donor["digest"])
    learner_digest = learner["digest"]
    parent_digest = birth["parent_digest"]
    require(learner_digest != parent_digest, "learner head and direct-parent prefix share a digest")
    source_before = snapshot(source)
    source_histories = source_before["catchment"]
    require(source_before.keys() == original_source.keys()
            and source_histories.keys() == original_books.keys() | {"donor", "learner"},
            "forking changed the source library layout beyond the two new histories")
    require(source_histories["main"] == original_books["main"] and source_histories["donor"] == donor_before,
            "forking changed the original main or donor bytes")
    learner_before = source_histories["learner"]

    compare = cli.call("compare", source, "main", "--other", "learner")
    expect_fields(compare, type="comparison", world="catchment", history="main", head=16)
    require(len(compare["comparisons"]) == 1, "expected one native comparison")
    pair = compare["comparisons"][0]
    expect_fields(pair, other="learner", other_head=7, through=7, first=0, first_event=0)
    expect_fields(pair["rows"][7], step=7)
    expect_fields(pair["rows"][7]["delta"], collect_denials=-1)

    destination = work / "handoff"
    carry = cli.call("carry", source, "learner", "--references-only", "--allow-parent", "main",
                     "--out", str(destination))
    expect_fields(carry, type="carried", world="catchment", root="histories")
    leaf, parent = carry["histories"]
    expect_fields(leaf, history="learner", role="leaf", scope="full-head", head=7, digest=learner_digest)
    expect_fields(parent, history="main", role="direct-parent", scope="dependency-prefix", head=0,
                  digest=parent_digest)
    bundle = Path(carry["path"])
    require(bundle.parent == destination and carry["histories_dir"] == str(bundle / "histories"),
            "carry returned a path outside the selected handoff")
    bundle_before = snapshot(bundle)
    require(set(bundle_before["histories"]) == {"catchment"}, "carry included another world")
    carried_books = bundle_before["histories"]["catchment"]
    require(set(carried_books) == {"main", "learner"} and carried_books["learner"] == learner_before,
            "carry did not preserve the learner bytes and only its selected parent prefix")

    recipient = work / "recipient"
    with detached_recipient(source, bundle, recipient) as received_root:
        received = cli.show(received_root, "learner", 7, *window)
        require(received == learner, "relocated handoff did not reproduce the learner")
        received_parent = cli.show(received_root, "main", 0)
        expect_fields(received_parent, digest=parent_digest)
        cli.reach("run", received_root, "learner", "learner", 16)
        resumed = cli.show(received_root, "learner", 16)
        earlier = cli.show(received_root, "learner", 16, *window, step=7)
        require(earlier["state"] == learner["state"] and earlier["events"] == learner["events"]
                and resumed["digest"] != learner_digest, "resumption rewrote the old learner step")
        require(snapshot(received_root / "catchment" / "main") == carried_books["main"],
                "resumption rewrote the carried parent")

    for path, before in ((source, source_before), (bundle, bundle_before)):
        require(snapshot(path) == before, f"existing bytes changed: {path}")

    return {
        "ok": True,
        "world": "catchment",
        "restarted_main": {"from_head": 3, "to_head": 16, "digest": main["digest"]},
        "fork": {"from": "main", "at": 0, "donor_digest": donor["digest"]},
        "step_7": {"main": "collect/denied", "learner": "rest/granted", "same_percept": True},
        "handoff": {
            "path": str(bundle), "learner_head": 7, "learner_digest": learner_digest,
            "parent_head": 0, "parent_digest": parent_digest, "includes_donor": False,
        },
        "recipient": {"path": str(recipient), "head": 16, "digest": resumed["digest"]},
        "source_and_handoff_unchanged": True,
    }


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bin", required=True, type=Path, help="absolute path to a trusted ORIGIN CLI")
    parser.add_argument("--work", required=True, type=Path, help="new absolute directory (parent must exist)")
    args = parser.parse_args(argv)
    try:
        result = check_backend(args.bin, args.work)
    except (CheckFailed, OSError, subprocess.TimeoutExpired, KeyError, IndexError, TypeError, ValueError) as err:
        print(f"backend check failed: {err}", file=sys.stderr)
        return 1
    print(json.dumps(result, indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
