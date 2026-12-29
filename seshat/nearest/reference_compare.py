"""Compare an outside result stream with an externally pinned reference."""

import argparse
from dataclasses import dataclass
from hashlib import sha256
import os
from pathlib import Path

from provided_reference import HEADER, InputError, input_rows, word
from reference_layers import DIGEST, INPUT_COUNTS, OUTPUT_COUNTS, verify


MAX_LINE = 128


@dataclass(frozen=True)
class Address:
    layer: str
    slot: int
    operation: str

    def __str__(self):
        return f"{self.layer}:{self.slot}:{self.operation}"


@dataclass(frozen=True)
class Comparison:
    """Coverage; rows count only fully compared rows, outputs count parsed words."""

    rows: int
    outputs: int
    different: int = 0
    complete: bool = True


class ComparisonError(ValueError):
    """A structural or bit-level difference in an outside result stream."""

    def __init__(self, kind, detail, *, address=None, line=None, column=None,
                 inputs=(), got=None, want=None, input_line=None, operation=None, stream=None):
        self.kind = kind
        self.address = address
        self.line = line
        self.column = column
        self.input_line = input_line
        self.operation = operation
        self.stream = stream
        self.inputs = inputs
        self.got = got
        self.want = want
        self.xor = got ^ want if kind == "result" else None
        self.highest_differing_bit = self.xor.bit_length() - 1 if self.xor else None
        self.integrity_error = None
        self.comparison = None
        self.expected_counts = None
        where = [stream] if stream else []
        if address is not None:
            where.append(str(address))
        if input_line is not None:
            where.append(f"input line {input_line}")
        if line is not None:
            where.append(f"{'output ' if input_line is not None else ''}line {line}")
        if address is None and operation is not None:
            where.append(operation)
        if column is not None:
            where.append(f"result {column}")
        message = " ".join(where) + ": " if where else ""
        super().__init__(message + detail)

    def __str__(self):
        message = super().__str__()
        if self.integrity_error is not None:
            message += f"\nStream integrity: {self.integrity_error}"
        if self.comparison is not None:
            stats = self.comparison
            status = "complete stream" if stats.complete else "incomplete stream"
            rows, outputs = str(stats.rows), str(stats.outputs)
            if self.expected_counts is not None:
                rows += f"/{self.expected_counts[0]}"
                outputs += f"/{self.expected_counts[1]}"
            message += (f"\nCompared {rows} rows and {outputs} result words; "
                        f"{stats.different} differing result words; {status}.")
        return message


def read_line(source, line, **location):
    location["line"] = line
    line = source.readline(MAX_LINE + 1)
    if not line:
        raise ComparisonError("missing", "missing line", **location)
    if len(line) > MAX_LINE:
        raise ComparisonError("layout", f"line exceeds {MAX_LINE} bytes", **location)
    if not line.endswith(b"\n"):
        raise ComparisonError("truncated", "line is not terminated by LF", **location)
    return line[:-1].removesuffix(b"\r")


def bound_outputs(source, count, where):
    operation, expected_inputs = where["operation"], where["inputs"]
    fields = read_line(source, **where).split(b" ")
    if fields[0] != operation.encode("ascii"):
        raise ComparisonError("operation", f"got {fields[0]!r}, want {operation}", **where)
    input_end = 1 + len(expected_inputs)
    integrity = None
    if len(fields) != input_end + count:
        integrity = ComparisonError("layout", f"got {len(fields) - 1} word columns, "
                                    f"want {len(expected_inputs) + count}", **where)
        if len(fields) < input_end:
            raise integrity
    try:
        inputs = tuple(word(field) for field in fields[1:input_end])
    except ValueError as error:
        raise ComparisonError("input", str(error), **where) from error
    if inputs != expected_inputs:
        actual = " ".join(f"{item:016x}" for item in inputs)
        expected = " ".join(f"{item:016x}" for item in expected_inputs)
        raise ComparisonError("input", f"got input {actual}, want {expected}", **where)
    return fields[input_end:], integrity


def compare_row(source, expected_outputs, where):
    fields, integrity = bound_outputs(source, len(expected_outputs), where)
    first, compared, different = None, 0, 0
    for column, (actual, want) in enumerate(zip(fields, expected_outputs), 1):
        try:
            got = word(actual)
        except ValueError as error:
            if integrity is None:
                integrity = ComparisonError("layout", str(error), column=column, **where)
            continue
        compared += 1
        if got != want:
            different += 1
            if first is None:
                bits = got ^ want
                inputs = " ".join(f"{item:016x}" for item in where["inputs"])
                detail = (f"inputs {inputs}; got {got:016x}, "
                          f"want {want:016x}; xor 0x{bits:x}, highest differing bit {bits.bit_length() - 1}")
                first = ComparisonError("result", detail, column=column, got=got, want=want, **where)
    return first, compared, different, integrity


def check_header(source, **where):
    if read_line(source, 1, **where) != HEADER[:-1]:
        raise ComparisonError("header", "expected nearest-binary64-v1 header", line=1, **where)


def check_footer(source, rows, **where):
    footer = rows + 2
    if read_line(source, footer, **where) != f"end {rows}".encode("ascii"):
        raise ComparisonError("footer", f"expected end {rows}", line=footer, **where)
    if source.read(1):
        raise ComparisonError("extra", "unexpected bytes after the completion line", line=footer + 1, **where)


def scan(source, cases, expected_counts=None):
    first, integrity = None, None
    checked_rows, compared, different = 0, 0, 0
    try:
        check_header(source)
        for where, expected in cases:
            mismatch, words, differences, malformed = compare_row(source, expected, where)
            compared += words
            different += differences
            first = first or mismatch
            if malformed is not None:
                raise malformed
            checked_rows += 1
        if not checked_rows:
            raise ComparisonError("input", "no input rows")
        if expected_counts is not None and (checked_rows, compared) != expected_counts:
            raise ComparisonError("layout", "compared counts do not match the verified receipt")
        check_footer(source, checked_rows)
    except ComparisonError as error:
        integrity = error
    stats = Comparison(checked_rows, compared, different, integrity is None)
    error = first or integrity
    if error is not None:
        error.comparison = stats
        error.expected_counts = expected_counts
        if first is not None:
            error.integrity_error = integrity
        raise error
    return stats


def block_cases(receipt, ops, inputs, answers):
    answer_rows = answers.splitlines()[1:-1]
    for index, input_row in enumerate(inputs.splitlines()):
        slot, position = divmod(index, len(ops))
        operation = ops[position]
        fields = input_row.split(b" ")
        where = {"address": Address(receipt["layer"], receipt["start"] + slot, operation),
                 "operation": operation, "line": index + 2,
                 "inputs": tuple(int(field, 16) for field in fields[1:])}
        yield where, tuple(int(field, 16) for field in answer_rows[index].split(b" ")[len(fields):])


def compare(block, results, expected):
    """Verify the external receipt pin and compare a different result file through EOF."""
    block, results = Path(block), Path(results)
    receipt, ops, inputs, answers = verify(block, expected)
    if not results.is_file():
        raise ComparisonError("file", "results must be a regular file")
    with results.open("rb") as source:
        if os.path.samestat(os.fstat(source.fileno()), (block / "answers.txt").stat()):
            raise ComparisonError("identity", "results are the pinned answers file itself or an alias")
        return scan(source, block_cases(receipt, ops, inputs, answers),
                    (receipt["rows"], receipt["outputs"]))


class PinnedStream:
    """Verify raw bytes before parsing and confirm the consumed bytes on completion."""

    def __init__(self, source, expected, label):
        self.source, self.expected, self.label = source, expected.lower(), label
        self.consumed = sha256()
        initial = sha256()
        for chunk in iter(lambda: source.read(65536), b""):
            initial.update(chunk)
        self.check(initial)
        source.seek(0)

    def check(self, digest):
        actual = digest.hexdigest()
        if actual != self.expected:
            raise ComparisonError("pin", f"SHA-256 mismatch: got {actual}, expected {self.expected}",
                                  stream=self.label)

    def readline(self, size):
        data = self.source.readline(size)
        self.consumed.update(data)
        return data

    def read(self, size):
        data = self.source.read(size)
        self.consumed.update(data)
        return data


def provided_cases(inputs, answers):
    rows = 0
    check_header(answers, stream="reference answers")
    try:
        for physical, operation, words in input_rows(inputs, INPUT_COUNTS):
            where = {"input_line": physical, "operation": operation, "inputs": words, "line": rows + 2}
            reference = dict(where, stream="reference answers")
            fields, malformed = bound_outputs(answers, OUTPUT_COUNTS[operation], reference)
            if malformed is not None:
                raise malformed
            expected = []
            for column, field in enumerate(fields, 1):
                try:
                    expected.append(word(field))
                except ValueError as error:
                    raise ComparisonError("layout", str(error), column=column, **reference) from error
            yield dict(where, stream="outside results"), expected
            rows += 1
    except InputError as error:
        raise ComparisonError("input", error.detail, input_line=error.line, stream="input file") from error
    if not rows:
        raise ComparisonError("input", "no input rows", stream="input file")
    check_footer(answers, rows, stream="reference answers")
    inputs.check(inputs.consumed)
    answers.check(answers.consumed)


def compare_provided(inputs, results, answers, expected_inputs, expected_answers):
    """Compare two result files against the original, separately pinned input bytes."""
    for name, pin in (("input file", expected_inputs), ("reference answers", expected_answers)):
        if not isinstance(pin, str) or not DIGEST.fullmatch(pin):
            raise ComparisonError("pin", "expected a 64-digit SHA-256 pin", stream=name)
    request, outside, trusted = map(Path, (inputs, results, answers))
    for name, path in (("input file", request), ("outside results", outside), ("reference answers", trusted)):
        if not path.is_file():
            raise ComparisonError("file", "must be a regular file", stream=name)
    with request.open("rb") as source, trusted.open("rb") as reference, outside.open("rb") as actual:
        if os.path.samestat(os.fstat(actual.fileno()), os.fstat(reference.fileno())):
            raise ComparisonError("identity", "results are the pinned answers file itself or an alias")
        pinned_inputs = PinnedStream(source, expected_inputs, "input file")
        pinned_answers = PinnedStream(reference, expected_answers, "reference answers")
        return scan(actual, provided_cases(pinned_inputs, pinned_answers))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=Path, metavar="BLOCK_OR_INPUT")
    parser.add_argument("results", type=Path)
    parser.add_argument("--expect", required=True, help="external receipt SHA-256, or raw input SHA-256 with --answers")
    parser.add_argument("--answers", type=Path, help="separate trusted answers for a supplied input file")
    parser.add_argument("--expect-answers", help="externally stored raw SHA-256 of --answers")
    args = parser.parse_args()
    if (args.answers is None) != (args.expect_answers is None):
        parser.error("--answers and --expect-answers must be used together")
    try:
        if args.answers is None:
            result = compare(args.source, args.results, args.expect)
        else:
            result = compare_provided(args.source, args.results, args.answers, args.expect, args.expect_answers)
    except (ValueError, OSError) as error:
        parser.exit(1, f"{error}\n")
    print(f"Matched {result.rows} rows and {result.outputs} result words; execution provenance not verified.")


if __name__ == "__main__":
    main()

