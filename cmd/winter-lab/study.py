"""Run a prescribed Winter Lab study with a trusted local winter-lab binary."""

import argparse
import hashlib
import json
from pathlib import Path
import subprocess
import sys

RUNS = ("pilot-v1", "speaking-v1", "silent-v1", "pilot-v2", "speaking-v2", "silent-v2")
MAX_PLAN_BYTES = 32 << 20


def read_input(path, limit):
    with path.open("rb") as source:
        raw = source.read(limit + 1)
    if len(raw) > limit:
        raise ValueError(f"{path.name} exceeds {limit} bytes")
    return raw


def unique_fields(pairs):
    fields = {}
    for key, value in pairs:
        if key in fields:
            raise ValueError(f"duplicate plan field: {key}")
        fields[key] = value
    return fields


def invalid_number(value):
    raise ValueError(f"invalid JSON number: {value}")


def check_pick(pick, horizon):
    if not isinstance(pick, dict) or not set(pick) <= {"days", "say", "to", "teach", "note"}:
        raise ValueError("each pick must use the documented Winter Lab fields")
    days = pick.get("days")
    if not isinstance(days, list) or len(days) != horizon or not all(isinstance(day, str) for day in days):
        raise ValueError(f"each pick needs exactly {horizon} daily action strings")


def parse_plan(raw, run):
    plan = json.loads(raw.decode("utf-8"), object_pairs_hook=unique_fields, parse_constant=invalid_number)
    required = {"schema", "question", "default"}
    if not isinstance(plan, dict) or not required <= set(plan) <= required | {"overrides"}:
        raise ValueError("plan needs schema, question, default and optional overrides")
    if type(plan["schema"]) is not int or plan["schema"] != 1:
        raise ValueError("expected study plan schema 1")
    question = plan["question"]
    if not isinstance(question, str) or not question.strip():
        raise ValueError("the study question must be a nonempty string")
    horizon = 5 if run.endswith("-v1") else 2
    seats = 8 if run.startswith("pilot-") else 24
    default = plan["default"]
    check_pick(default, horizon)

    changes = plan.get("overrides", [])
    if not isinstance(changes, list):
        raise ValueError("overrides must be an array")
    overrides = {}
    for item in changes:
        if not isinstance(item, dict) or set(item) != {"day", "id", "pick"}:
            raise ValueError("each override needs day, id and pick")
        day, resident = item["day"], item["id"]
        if type(day) is not int or not 1 <= day <= 90 or (day - 1) % horizon:
            raise ValueError(f"{day!r} is not a possible decision dawn for {run}")
        if type(resident) is not int or not 1 <= resident <= seats:
            raise ValueError(f"{resident!r} is not a resident ID for {run}")
        key = day, resident
        if key in overrides:
            raise ValueError(f"duplicate override for day {day}, resident {resident}")
        check_pick(item["pick"], horizon)
        overrides[key] = item["pick"]
    return question, default, overrides


def drive(command, default, overrides):
    used = set()
    finished = False
    with subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE, encoding="utf-8") as world:
        for line in world.stdout:
            frame = json.loads(line)
            if finished or not isinstance(frame, dict):
                raise ValueError("unexpected line in the native serve protocol")
            if frame.get("done") is True:
                finished = True
                world.stdin.close()
                continue
            asks = frame.get("asks")
            if frame.get("applied") != 0 or not isinstance(asks, list) or not asks:
                raise ValueError("expected an unapplied dawn in the fresh study journal")
            answers = []
            for ask in asks:
                if not isinstance(ask, dict):
                    raise ValueError("invalid dawn offer")
                day, resident, receipt = ask.get("day"), ask.get("id"), ask.get("input_sha256")
                if type(day) is not int or type(resident) is not int or not isinstance(receipt, str):
                    raise ValueError("dawn offer is missing its decision receipt")
                key = day, resident
                answers.append({"day": day, "id": resident, "input_sha256": receipt,
                                "pick": overrides.get(key, default)})
                used.add(key)
            world.stdin.write(json.dumps(answers, ensure_ascii=False, allow_nan=False) + "\n")
            world.stdin.flush()
        if world.wait() != 0 or not finished:
            raise ValueError("native serve did not finish; a journal prefix may remain")
    return sorted(overrides.keys() - used)


def native_report(command, run, rules, *, complete=False):
    raw = subprocess.run(command, stdout=subprocess.PIPE, check=True).stdout
    report = json.loads(raw)
    if not isinstance(report, dict) or report.get("Run") != run or report.get("Version") != rules:
        raise ValueError("native report does not match this study's run and rule set")
    if complete and report.get("Complete") is not True:
        raise ValueError("native replay did not verify a complete journal")
    return raw


def digest_file(path):
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for block in iter(lambda: source.read(65536), b""):
            digest.update(block)
    return digest.hexdigest()


def run_study(engine, weather, plan_path, run, output):
    forcing = read_input(weather, 64 << 10)
    plan = read_input(plan_path, MAX_PLAN_BYTES)
    question, default, overrides = parse_plan(plan, run)
    output = output.absolute()
    output.mkdir()
    forcing_path = output / "forcing.json"
    forcing_path.write_bytes(forcing)
    (output / "plan.json").write_bytes(plan)
    arguments = [str(forcing_path), str(output), run]

    unused = drive(engine + ["serve", *arguments], default, overrides)
    rules = int(run[-1])
    journal = output / f"{run}.winterlab.journal"
    journal_digest = digest_file(journal)
    replay = native_report(engine + ["replay", *arguments], run, rules, complete=True)
    effects = native_report(engine + ["effects", *arguments], run, rules)
    if digest_file(journal) != journal_digest:
        raise ValueError("the study journal changed during detached inspection")
    (output / "replay.json").write_bytes(replay)
    (output / "effects.json").write_bytes(effects)
    result = {
        "schema": 1,
        "complete": True,
        "question": question,
        "run": run,
        "forcing_sha256": hashlib.sha256(forcing).hexdigest(),
        "plan_sha256": hashlib.sha256(plan).hexdigest(),
        "journal_sha256": journal_digest,
        "unused_overrides": [{"day": day, "id": resident} for day, resident in unused],
    }
    (output / "study.json").write_text(json.dumps(result, indent=2) + "\n", encoding="utf-8")
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--engine", type=Path, required=True, help="trusted local winter-lab executable")
    parser.add_argument("--weather", type=Path, required=True, help="your Winter Lab weather JSON")
    parser.add_argument("--plan", type=Path, required=True, help="your prescribed plans and research question")
    parser.add_argument("--run", choices=RUNS, required=True)
    parser.add_argument("--out", type=Path, required=True, help="a new directory for inputs, journal and reports")
    args = parser.parse_args()
    try:
        engine = [str(args.engine.resolve(strict=True))]
        result = run_study(engine, args.weather, args.plan, args.run, args.out)
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        print(f"winter-lab study: {error}", file=sys.stderr)
        return 1
    print(json.dumps(result))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
