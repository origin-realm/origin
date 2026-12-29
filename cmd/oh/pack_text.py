"""Pack one local UTF-8 text with a trusted, matching Oh executable."""

import hashlib
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import unicodedata


USAGE = (
    "Usage: python -I -B cmd/oh/pack_text.py "
    "--oh <absolute-oh-executable> --file <absolute-utf8-file> "
    "--out <new-absolute-directory>"
)
MAX_BYTES = 2 * 1024 * 1024
QUESTION = "Keep this text as the original for handover."
# Match Go's unicode.IsSpace, including its treatment of a UTF-8 BOM as text.
WHITE_SPACE = " \t\n\v\f\r\u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

if os.name == "nt":
    import ctypes

    kernel = ctypes.WinDLL("kernel32", use_last_error=True)
    drive_type = kernel.GetDriveTypeW
    drive_type.argtypes = [ctypes.c_wchar_p]
    drive_type.restype = ctypes.c_uint
    file_attributes = kernel.GetFileAttributesW
    file_attributes.argtypes = [ctypes.c_wchar_p]
    file_attributes.restype = ctypes.c_uint
    WINDOWS_DEVICES = {"CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$"}
    WINDOWS_DEVICES.update(
        prefix + digit for prefix in ("COM", "LPT") for digit in "0123456789¹²³"
    )


class PackError(Exception):
    """An error safe to display without arguments, file names, or file data."""


def local_path(raw, option):
    error = PackError(option + " needs an ordinary absolute local path.")
    if any(unicodedata.category(char) in {"Cc", "Cs"} for char in raw):
        raise error

    path = Path(raw)
    if not path.is_absolute():
        raise error
    if os.name == "nt":
        if len(path.drive) != 2 or path.drive[0].upper() not in "ABCDEFGHIJKLMNOPQRSTUVWXYZ":
            raise error
        # Do not look up components on network drives or device paths.
        if drive_type(path.anchor) not in {2, 3, 5, 6}:
            raise error
        parts = raw.replace("\\", "/")[3:].split("/")
        for part in parts:
            stem = part.split(".", 1)[0].rstrip(" ").upper()
            if part.endswith((" ", ".")) or any(char in '<>:"|?*' for char in part):
                raise error
            if stem in WINDOWS_DEVICES:
                raise error
    else:
        parts = raw[1:].split("/")
    if any(part in {"", ".", ".."} for part in parts):
        raise error
    return path


def existing_path(path, directory):
    """Inspect ancestors from the root down without crossing a link."""
    for current in (*reversed(path.parents), path):
        if os.name == "nt":
            # lstat alone may open reparse points that are not name surrogates.
            attrs = file_attributes("\\\\?\\" + str(current))
            if attrs == 0xFFFFFFFF or attrs & stat.FILE_ATTRIBUTE_REPARSE_POINT:
                raise OSError
        info = current.lstat()
        expected_type = stat.S_ISDIR if current != path or directory else stat.S_ISREG
        if not expected_type(info.st_mode):
            raise OSError
    if os.name == "nt" and path.resolve(strict=True) != path:
        # Reject aliases such as short names without requiring exact letter case.
        raise OSError
    return info


def same_file_version(before, after, *, cross_stat=False):
    return (
        os.path.samestat(before, after)
        and before.st_size == after.st_size
        and before.st_mtime_ns == after.st_mtime_ns
        # On Windows a path stat and a descriptor stat can report different creation times.
        and (cross_stat and os.name == "nt" or before.st_ctime_ns == after.st_ctime_ns)
    )


def read_original(path):
    try:
        before = existing_path(path, directory=False)
        flags = os.O_RDONLY | getattr(os, "O_BINARY", 0)
        flags |= getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
        with os.fdopen(os.open(path, flags), "rb") as stream:
            opened = os.fstat(stream.fileno())
            if not same_file_version(before, opened, cross_stat=True):
                raise OSError
            raw = stream.read(MAX_BYTES + 1)
            if not same_file_version(opened, os.fstat(stream.fileno())):
                raise OSError
        if not same_file_version(before, existing_path(path, directory=False)):
            raise OSError
    except OSError:
        raise PackError("--file must be a readable, stable, link-free local file.") from None

    error = PackError("--file must contain nonblank UTF-8 text of at most 2 MiB.")
    if not raw or len(raw) > MAX_BYTES:
        raise error
    try:
        text = raw.decode("utf-8")
    except UnicodeDecodeError:
        raise error from None
    if not text.strip(WHITE_SPACE):
        raise error
    return raw


def run_oh(executable, executable_info, work, error, *args, capture=True):
    try:
        if not same_file_version(executable_info, existing_path(executable, directory=False)):
            raise OSError
        result = subprocess.run(
            [str(executable), *map(str, args)],
            cwd=work,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE if capture else subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            check=True,
        )
    except (OSError, subprocess.CalledProcessError):
        raise PackError(error) from None
    return result.stdout


def unique_keys(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError
        result[key] = value
    return result


def receipt(raw, error):
    try:
        value = json.loads(raw.decode("utf-8"), object_pairs_hook=unique_keys)
    except (ValueError, RecursionError):
        raise PackError(error) from None
    if not isinstance(value, dict):
        raise PackError(error)
    return value


def pack(options):
    executable = local_path(options["--oh"], "--oh")
    source = local_path(options["--file"], "--file")
    work = local_path(options["--out"], "--out")
    try:
        executable_info = existing_path(executable, directory=False)
        if os.name == "nt" and executable.suffix.lower() != ".exe":
            raise OSError
        if os.name != "nt" and not os.access(executable, os.X_OK):
            raise OSError
    except OSError:
        raise PackError("--oh must be a trusted, link-free local Oh executable.") from None
    raw = read_original(source)
    sha = hashlib.sha256(raw).hexdigest()
    task_id = "text-" + sha[:16]

    private = work / "private"
    staged = private / "original.bin"
    ledger = private / "materials"
    exported = work / "carry"
    try:
        existing_path(work.parent, directory=True)
        work.mkdir(mode=0o700)  # Exclusive; never reuse an existing output.
        private.mkdir(mode=0o700)
        with staged.open("xb") as stream:
            stream.write(raw)
    except OSError:
        raise PackError("--out must be a new directory in a writable, link-free local parent.") from None

    material = ("--ledger", ledger, "--material")
    send_error = "Oh did not register the expected original. Retry with a new --out directory."
    try:
        filed = receipt(run_oh(
            executable, executable_info, work, send_error,
            *material, "resident", "question", "--id", task_id, "--words", QUESTION,
            "--original", staged,
        ), send_error)
        task = filed["task"]
        if task["task"] != task_id or task["question"]["material"] != sha:
            raise PackError(send_error)
    except (KeyError, TypeError):
        raise PackError(send_error) from None
    try:
        staged.unlink()  # Only the temporary copy created in this invocation.
    except OSError:
        raise PackError("Could not remove the private staging copy. Retry with a new --out directory.") from None

    carry_error = "Oh did not create one standalone bundle. Retry with a new --out directory."
    # Carry prints a command hint. Ignore it completely; select the bundle on disk.
    run_oh(executable, executable_info, work, carry_error,
           *material, "replay", "--carry", exported, capture=False)
    try:
        existing_path(exported, directory=True)
        bundle, = exported.iterdir()
        existing_path(bundle / "this-ledger", directory=True)
        if {item.name for item in bundle.iterdir()} != {"this-ledger"}:
            raise OSError
    except (OSError, ValueError):
        raise PackError(carry_error) from None

    verify_error = "The bundle did not verify as the same one original. Retry with a new --out directory."
    checked = receipt(run_oh(
        executable, executable_info, work, verify_error,
        "read-bundle", bundle, "summary",
    ), verify_error)
    # Oh's portable summary replays the ledger and verifies the actual original
    # bytes against the content digest before returning their length and digest.
    tasks = checked.get("tasks")
    if not isinstance(tasks, list) or len(tasks) != 1 or not isinstance(tasks[0], dict):
        raise PackError(verify_error)
    original = tasks[0]
    if (original.get("id") != task_id or original.get("originalRef") != sha
            or type(original.get("originalBytes")) is not int
            or original["originalBytes"] != len(raw)):
        raise PackError(verify_error)
    return {"bundle": bundle.as_posix(), "taskId": task_id, "bytes": len(raw), "sha256": sha}


def main(args):
    flags = args[::2]
    if len(args) != 6 or set(flags) != {"--oh", "--file", "--out"}:
        print(USAGE, file=sys.stderr)
        return 2
    try:
        result = pack(dict(zip(flags, args[1::2])))
        sys.stdout.buffer.write((json.dumps(result, ensure_ascii=False, indent=2) + "\n").encode("utf-8"))
        sys.stdout.buffer.flush()
    except PackError as error:
        print("pack_text:", error, file=sys.stderr)
        return 1
    except KeyboardInterrupt:
        print("pack_text: Interrupted. Do not share the output.", file=sys.stderr)
        return 1
    except (OSError, UnicodeError):
        print("pack_text: Could not complete the package. Retry with a new --out directory.", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
