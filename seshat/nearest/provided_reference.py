"""Write a replayable nearest reference file from explicitly supplied words."""

import argparse
from itertools import count
from pathlib import Path
import re

HEADER = b"nearest-binary64-v1\n"
MAX_INPUT_LINE = 256
HEX_WORD = re.compile(rb"[0-9a-fA-F]{16}")


class InputError(ValueError):
    def __init__(self, line, detail):
        self.line, self.detail = line, detail
        super().__init__(f"line {line}: {detail}")


def word(field):
    if not HEX_WORD.fullmatch(field):
        raise ValueError("each word must have 16 hexadecimal digits")
    return int(field, 16)


def require_oracle():
    """Load the arithmetic dependency only when computing answers."""
    try:
        import reference_oracle
    except ModuleNotFoundError as error:
        if error.name != "gmpy2":
            raise
        raise ValueError("generating or replaying answers requires gmpy2 with MPFR") from error
    return reference_oracle


def input_rows(source, input_counts):
    """Yield physical line, operation and words in the original input order."""
    for line_number in count(1):
        line = source.readline(MAX_INPUT_LINE + 1)
        if not line:
            break
        if len(line) > MAX_INPUT_LINE:
            raise InputError(line_number, f"input line exceeds {MAX_INPUT_LINE} bytes")
        line = line.strip()
        if not line or line.startswith(b"#"):
            continue
        try:
            operation, *fields = line.split()
            name = operation.decode("ascii")
            arity = input_counts.get(name)
            if arity is None:
                raise ValueError(f"unknown operation {name!r}")
            if len(fields) != arity:
                raise ValueError(f"{name} requires {arity} input words, got {len(fields)}")
            words = tuple(word(field) for field in fields)
        except ValueError as error:
            raise InputError(line_number, str(error)) from error
        yield line_number, name, words


def write_answers(source, destination):
    """Read one input or comment at a time and seal only a complete answer file."""
    oracle = require_oracle()
    input_counts = {name: entry[0] for name, entry in oracle.OPERATIONS.items()}
    destination.write(HEADER)
    rows = 0
    for line_number, name, words in input_rows(source, input_counts):
        try:
            outputs = oracle.answer(name, *words)
        except (ValueError, oracle.CertificationError) as error:
            raise ValueError(f"line {line_number}: {error}") from error

        destination.write(name.encode("ascii") + b" " + oracle._word_bytes(words + outputs))
        rows += 1

    if rows == 0:
        raise ValueError("no input rows")
    destination.write(f"end {rows}\n".encode("ascii"))
    return rows


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("inputs", type=Path, help="local text file of operation names and input words")
    parser.add_argument("answers", type=Path, help="new output file; existing files are not modified")
    args = parser.parse_args()
    try:
        require_oracle()
        with args.inputs.open("rb") as source, args.answers.open("xb") as destination:
            rows = write_answers(source, destination)
    except (ValueError, OSError) as error:
        parser.exit(1, f"could not create answers from {args.inputs}: {error}\n")
    print(f"Wrote {rows} certified rows.")


if __name__ == "__main__":
    main()
