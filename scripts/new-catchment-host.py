"""Create an independent, editable Catchment host from this ORIGIN tree."""

import argparse
import json
import os
from pathlib import Path
import re
import stat
import sys


ORIGIN = "github.com/origin-realm/origin"
HOST = "example.invalid/catchment-host"
TEMPLATE = Path("hosts/catchment")
SELF_IMPORT = f"{ORIGIN}/{TEMPLATE.as_posix()}"
PUBLIC_IMPORTS = {
    f"{ORIGIN}/{package}"
    for package in (
        "chronos",
        "genesis",
        "kernel",
        "nous/oracle",
        "nous/resident",
        "nous/resident/attemptstore",
        "proto/spec",
        "worldpack/catchment",
    )
}
ORIGIN_REFERENCE = re.compile(rf"{re.escape(ORIGIN)}/[A-Za-z0-9_./~+-]+")
GO_FILES = (
    "cmd/catchment/main.go",
    "cmd/catchment/source_commands.go",
    "engine.go",
    "experiment.go",
    "handoff.go",
    "host.go",
    "law.go",
    "policy.go",
    "resident.go",
    "source.go",
    "world.go",
)
SELF_IMPORT_FILES = {"cmd/catchment/main.go", "cmd/catchment/source_commands.go"}
PUBLIC_DEPENDENCIES = {"go.starlark.net", "golang.org/x/sys"}
GO_IMPORT = re.compile(r'(?:[A-Za-z_][A-Za-z_0-9]*[ \t]+|\.[ \t]+)?"([A-Za-z0-9_./~+-]+)"(?:[ \t]*//.*)?')


def plain_stat(path):
    info = path.lstat()
    if stat.S_ISLNK(info.st_mode) or (
        getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT
    ):
        raise ValueError(f"Links and reparse points are not supported: {path}")
    return info


def windows_reserved_name(path):
    if hasattr(os.path, "isreserved"):
        return os.path.isreserved(path)
    return path.is_reserved()


def check_name(path):
    if os.name == "nt" and (
        windows_reserved_name(path)
        or path.name.endswith((".", " "))
        or re.search(r'[<>:"|?*\x00-\x1f]', path.name)
    ):
        raise ValueError(f"Invalid or ambiguous Windows path: {path}")


def absolute_path(path):
    if os.name == "nt" and (
        (path.drive and not re.fullmatch(r"[A-Za-z]:", path.drive))
        or (path.anchor and not path.is_absolute())
    ):
        raise ValueError(f"Expected a local, unambiguous path: {path}")
    return path if path.is_absolute() else Path.cwd() / path


def checked_directory(path):
    # Inspect components before collapsing '..' so it cannot hide a link.
    current = Path(path.anchor)
    identities = [plain_stat(current)]
    if not stat.S_ISDIR(identities[0].st_mode):
        raise ValueError(f"Expected a directory: {current}")
    for part in path.parts[1:]:
        if part == "..":
            if len(identities) > 1:
                current = current.parent
                identities.pop()
            continue
        current /= part
        check_name(current)
        info = plain_stat(current)
        if not stat.S_ISDIR(info.st_mode):
            raise ValueError(f"Expected a directory: {current}")
        identities.append(info)
    return current, identities


def regular_bytes(path):
    if not stat.S_ISREG(plain_stat(path).st_mode):
        raise ValueError(f"Expected a regular source file: {path}")
    return path.read_bytes()


def production_files(template):
    found = set()
    directories = [template]
    while directories:
        for entry in directories.pop().iterdir():
            info = plain_stat(entry)
            if stat.S_ISDIR(info.st_mode):
                directories.append(entry)
            elif entry.name.endswith(".go") and not entry.name.endswith("_test.go"):
                if not stat.S_ISREG(info.st_mode):
                    raise ValueError(f"Expected a regular Go source file: {entry}")
                found.add(entry.relative_to(template).as_posix())
    return found


def export_go(relative, raw):
    source = raw.decode("utf-8")
    # These reviewed files all use one plain, grouped Go import declaration.
    declarations = list(re.finditer(r"(?m)^[ \t]*import\b[^\r\n]*", source))
    block = re.search(r"(?ms)^import[ \t]+\([ \t]*\r?\n(.*?)^\)[ \t]*\r?$", source)
    if len(declarations) != 1 or not block or block.start() != declarations[0].start():
        raise ValueError(f"Unsupported Go import layout in {relative}")
    imports = []
    for line in block.group(1).splitlines():
        line = line.strip()
        if not line or line.startswith("//"):
            continue
        spec = GO_IMPORT.fullmatch(line)
        if not spec:
            raise ValueError(f"Unsupported Go import in {relative}")
        imports.append(spec[1])

    literal = f'"{SELF_IMPORT}"'
    count = 1 if relative in SELF_IMPORT_FILES else 0
    if imports.count(SELF_IMPORT) != count or source.count(literal) != count:
        raise ValueError(f"Unexpected Catchment self-imports in {relative}")
    source = source.replace(literal, f'"{HOST}"')
    unexpected = set(ORIGIN_REFERENCE.findall(source)) - PUBLIC_IMPORTS
    if ORIGIN in imports or unexpected:
        references = ", ".join(sorted(unexpected)) or ORIGIN
        raise ValueError(f"Unexpected ORIGIN source reference in {relative}: {references}")
    if re.search(r"(?m)^//go:embed\b", source):
        raise ValueError(f"Unexpected embedded-file dependency in {relative}")
    return source.encode("utf-8")


def module_files(source):
    lines = [
        line.partition("//")[0].strip()
        for line in regular_bytes(source / "go.mod").decode("utf-8").splitlines()
    ]
    lines = [line for line in lines if line]
    if len(lines) < 4 or lines[0] != f"module {ORIGIN}" or lines[2] != "require (" or lines[-1] != ")":
        raise ValueError("Unsupported ORIGIN go.mod layout; use the matching source release")
    language = re.fullmatch(r"go (1\.\d+(?:\.\d+)?)", lines[1])
    if not language:
        raise ValueError("Expected the ORIGIN Go version in go.mod")
    requirements = {}
    for line in lines[3:-1]:
        match = re.fullmatch(r"(\S+)\s+(v[0-9][0-9A-Za-z.+-]*)", line)
        if not match or match[1] in requirements:
            raise ValueError("Unexpected requirements in ORIGIN go.mod")
        requirements[match[1]] = match[2]
    if requirements.keys() != PUBLIC_DEPENDENCIES:
        raise ValueError("ORIGIN dependencies differ from the reviewed Catchment host release")

    expected = {
        (package, version + suffix)
        for package, version in requirements.items()
        for suffix in ("", "/go.mod")
    }
    sums = {}
    for line in regular_bytes(source / "go.sum").decode("ascii").splitlines():
        fields = line.split()
        key = tuple(fields[:2])
        if key not in expected:
            continue
        if len(fields) != 3 or key in sums or not re.fullmatch(r"h1:[A-Za-z0-9+/]{43}=", fields[2]):
            raise ValueError("Invalid reviewed dependency checksum in ORIGIN go.sum")
        sums[key] = " ".join(fields)
    if sums.keys() != expected:
        raise ValueError("ORIGIN go.sum is missing a reviewed dependency checksum")

    indirect = "\n".join(f"\t{key} {requirements[key]} // indirect" for key in sorted(requirements))
    replacement = json.dumps(source.as_posix(), ensure_ascii=False)
    mod = (
        f"module {HOST}\n\n"
        f"go {language[1]}\n\n"
        f"require {ORIGIN} v0.0.0\n\n"
        f"require (\n{indirect}\n)\n\n"
        f"replace {ORIGIN} => {replacement}\n"
    )
    checksum_text = "\n".join(sums[key] for key in sorted(sums)) + "\n"
    return {"go.mod": mod.encode("utf-8"), "go.sum": checksum_text.encode("ascii")}


def scaffold(destination):
    script = absolute_path(Path(__file__))
    scripts, _ = checked_directory(script.parent)
    if not stat.S_ISREG(plain_stat(scripts / script.name).st_mode):
        raise ValueError("Expected an ordinary Catchment scaffold script")
    source, source_chain = checked_directory(scripts.parent.resolve(strict=True))

    target = absolute_path(destination)
    if target == target.parent or target.name == "..":
        raise ValueError("A new destination directory name is required")
    check_name(target)
    parent_path, _ = checked_directory(target.parent)
    parent, parent_chain = checked_directory(parent_path.resolve(strict=True))
    target = parent / target.name
    if (
        source == target
        or target in source.parents
        or any(os.path.samestat(source_chain[-1], item) for item in parent_chain)
    ):
        raise ValueError("The destination must be outside the ORIGIN source tree")
    try:
        target.lstat()
    except FileNotFoundError:
        pass
    else:
        raise ValueError(f"The destination already exists: {target}")

    template, _ = checked_directory(source / TEMPLATE)
    found = production_files(template)
    wanted = set(GO_FILES)
    if found != wanted:
        missing = ", ".join(sorted(wanted - found)) or "none"
        extra = ", ".join(sorted(found - wanted)) or "none"
        raise ValueError(f"Catchment source file list changed (missing: {missing}; extra: {extra})")
    files = module_files(source)
    for relative in GO_FILES:
        path = template / relative
        checked_directory(path.parent)
        files[relative] = export_go(relative, regular_bytes(path))

    # Recheck the existing parent before claiming the final name exclusively.
    _, current_chain = checked_directory(parent)
    if not os.path.samestat(parent_chain[-1], current_chain[-1]):
        raise ValueError("The destination parent changed during preflight")
    target.mkdir()
    try:
        (target / "cmd").mkdir()
        (target / "cmd/catchment").mkdir()
        for relative, contents in files.items():
            with (target / relative).open("xb") as stream:
                stream.write(contents)
    except OSError as error:
        raise ValueError(
            f"Could not finish the new host at {target}: {error}. "
            "No created files were removed; retry with a fresh path."
        ) from error


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("destination", type=Path, help="a fresh directory outside the ORIGIN source tree")
    args = parser.parse_args()
    try:
        scaffold(args.destination)
    except (OSError, ValueError) as error:
        parser.exit(1, f"new-catchment-host: {error}\n")
    print("Created the Catchment host. Edit law.go; the command is in cmd/catchment.")


if __name__ == "__main__":
    main()
