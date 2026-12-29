#!/usr/bin/env python3
"""Compare two supplied RunHS94 short-case replays without running the case."""

import argparse
import json
import os
from pathlib import Path
import re
import stat
from dataclasses import dataclass

SCHEMA = (
    "step", "epoch_id", "clock_version", "dry_rule", "t_us", "sealed_t_us",
    "mass_kg", "sha256",
)
CONTRACT = {
    "epoch_id": "genesis-pmip4-lgm-21ka-v1",
    "clock_version": "efaf4c00",
    "dry_rule": "hs94-go-dry-v2",
}
STEP_US = 450_000_000
HOUR_US = 3_600_000_000
MAX_FILE_BYTES = 128 * 1024
MAX_LINE_BYTES = 8 * 1024
POSITIVE_DECIMAL = re.compile(r"[1-9][0-9]*")
DIGEST = re.compile(r"[0-9a-f]{64}")


@dataclass
class Trace:
    raw: bytes
    records: dict


class InvalidInput(ValueError):
    def __init__(self, code, *, line=None, step=None, field=None):
        super().__init__(code)
        self.detail = {"code": code}
        for key, value in (("line", line), ("step", step), ("field", field)):
            if value is not None:
                self.detail[key] = value


class Parser(argparse.ArgumentParser):
    def error(self, message):
        raise InvalidInput("invalid_arguments") from None


def step_count(value):
    if value not in {str(n) for n in range(1, 11)}:
        raise argparse.ArgumentTypeError("expected an integer from 1 through 10")
    return int(value)


def arguments(argv):
    parser = Parser(
        allow_abbrev=False,
        description="Compare files for the same RunHS94 short case and conditions. "
                    "Does not run HS94, validate provenance, or recompute state SHA-256.",
        epilog="Exit 0: complete byte match. Exit 1: formatting, record, or digest "
               "difference. Exit 2: invalid input. Results are one JSON object.",
    )
    parser.add_argument("--steps", type=step_count, required=True, metavar="N",
                        help="required declared step count (1 through 10)")
    parser.add_argument("left_summaries", metavar="LEFT_SUMMARIES")
    parser.add_argument("right_summaries", metavar="RIGHT_SUMMARIES")
    parser.add_argument("--left-seals", metavar="LEFT_SEALS",
                        help="optional hourly seals; also provide --right-seals")
    parser.add_argument("--right-seals", metavar="RIGHT_SEALS",
                        help="optional hourly seals; also provide --left-seals")
    return parser.parse_args(argv)


def read_file(filename):
    path = Path(filename).absolute()
    try:
        for part in (*reversed(path.parents), path):
            info = part.lstat()
            if stat.S_ISLNK(info.st_mode) or (
                getattr(info, "st_file_attributes", 0) & getattr(stat, "FILE_ATTRIBUTE_REPARSE_POINT", 0)
            ):
                raise InvalidInput("linked_path")
        if not stat.S_ISREG(info.st_mode):
            raise InvalidInput("not_regular_file")
        if info.st_size > MAX_FILE_BYTES:
            raise InvalidInput("file_too_large")
        flags = (os.O_RDONLY | getattr(os, "O_BINARY", 0) | getattr(os, "O_NOFOLLOW", 0)
                 | getattr(os, "O_NONBLOCK", 0))
        with os.fdopen(os.open(path, flags), "rb") as source:
            if not stat.S_ISREG(os.fstat(source.fileno()).st_mode):
                raise InvalidInput("not_regular_file")
            raw = source.read(MAX_FILE_BYTES + 1)
    except OSError:
        raise InvalidInput("file_unreadable") from None
    if len(raw) > MAX_FILE_BYTES:
        raise InvalidInput("file_too_large")
    return raw


def unique_object(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise InvalidInput("duplicate_json_key", field=key if key in SCHEMA else None)
        result[key] = value
    return result


def reject_number(_):
    raise InvalidInput("invalid_json_number")


def short_integer(token):
    # Only "step" is a JSON number. A mass is an unbounded decimal string
    # within the input size limit and is never converted to float or int.
    if len(token) > 2:
        return reject_number(token)
    return int(token)


def parse_record(line, number, step):
    if len(line) > MAX_LINE_BYTES:
        raise InvalidInput("line_too_long", line=number, step=step)
    try:
        record = json.loads(
            line.decode("utf-8"), object_pairs_hook=unique_object,
            parse_int=short_integer, parse_float=reject_number, parse_constant=reject_number,
        )
    except InvalidInput as error:
        error.detail.update(line=number, step=step)
        raise
    except (ValueError, RecursionError):
        raise InvalidInput("invalid_json", line=number, step=step) from None
    if not isinstance(record, dict) or record.keys() != set(SCHEMA):
        raise InvalidInput("unexpected_fields", line=number, step=step)

    time_us = step * STEP_US
    expected = {
        "step": step,
        **CONTRACT,
        "t_us": str(time_us),
        "sealed_t_us": str(time_us // HOUR_US * HOUR_US),
    }
    for key, value in expected.items():
        if type(record[key]) is not type(value) or record[key] != value:
            raise InvalidInput("unexpected_value", line=number, step=step, field=key)
    for field, pattern in (("mass_kg", POSITIVE_DECIMAL), ("sha256", DIGEST)):
        value = record[field]
        if not isinstance(value, str) or pattern.fullmatch(value) is None:
            raise InvalidInput("unexpected_value", line=number, step=step, field=field)
    return record


def parse_trace(raw, steps):
    if not raw:
        lines = []
    else:
        lines = raw.split(b"\n")
        if raw.endswith(b"\n"):
            lines.pop()

    records = {}
    mass = None
    for number, (line, step) in enumerate(zip(lines, steps), start=1):
        record = parse_record(line, number, step)
        if mass is not None and record["mass_kg"] != mass:
            raise InvalidInput("mass_not_conserved", line=number, step=step, field="mass_kg")
        mass = record["mass_kg"]
        records[step] = record
    if len(lines) < len(steps):
        raise InvalidInput("missing_records", line=len(lines) + 1, step=steps[len(lines)])
    if len(lines) > len(steps):
        raise InvalidInput("extra_records", line=len(steps) + 1)
    return Trace(raw, records)


def first_byte_difference(left, right):
    for offset, (a, b) in enumerate(zip(left, right)):
        if a != b:
            break
    else:
        if len(left) == len(right):
            return None
        offset = min(len(left), len(right))
    return {"line": left.count(b"\n", 0, offset) + 1, "byte_offset": offset}


def differing_fields(left, right):
    return [key for key in SCHEMA if left[key] != right[key]]


def compare_traces(left, right):
    byte_difference = first_byte_difference(left.raw, right.raw)
    record_difference = None
    for step, record in left.records.items():
        fields = differing_fields(record, right.records[step])
        if fields:
            record_difference = {
                "kind": "sha256_mismatch" if fields == ["sha256"] else "record_mismatch",
                "step": step,
                "field": fields[0],
                "fields": fields,
            }
            break
    return {
        "records": len(left.records),
        "byte_equal": byte_difference is None,
        "first_byte_difference": byte_difference,
        "first_record_difference": record_difference,
    }


def compare(args):
    result = {
        "status": "invalid_input", "steps": args.steps,
        "first_difference": None, "streams": {}, "errors": [],
    }
    if (args.left_seals is None) != (args.right_seals is None):
        result["errors"].append({
            "side": "both", "stream": "hourly_seals", "code": "seal_arguments_must_be_paired",
        })
        return result

    steps = range(1, args.steps + 1)
    seal_steps = tuple(step for step in steps if step * STEP_US % HOUR_US == 0)
    streams = [("summaries", args.left_summaries, args.right_summaries, steps)]
    if args.left_seals is not None:
        streams.append(("hourly_seals", args.left_seals, args.right_seals, seal_steps))
    traces = {}
    for stream, left, right, expected in streams:
        for side, path in (("left", left), ("right", right)):
            try:
                traces[stream, side] = parse_trace(read_file(path), expected)
            except InvalidInput as error:
                result["errors"].append({"side": side, "stream": stream, **error.detail})

    if args.left_seals is not None:
        for side in ("left", "right"):
            summary = traces.get(("summaries", side))
            seals = traces.get(("hourly_seals", side))
            if summary is None or seals is None:
                continue
            for line, (step, seal) in enumerate(seals.records.items(), start=1):
                fields = differing_fields(summary.records[step], seal)
                if fields:
                    result["errors"].append({
                        "side": side, "stream": "hourly_seals", "code": "seal_summary_mismatch",
                        "line": line, "step": step, "field": fields[0], "fields": fields,
                    })
    if result["errors"]:
        return result

    result["streams"] = {
        stream: compare_traces(traces[stream, "left"], traces[stream, "right"])
        for stream, _, _, _ in streams
    }
    record_differences = [
        {"stream": stream, **detail["first_record_difference"]}
        for stream, detail in result["streams"].items() if detail["first_record_difference"] is not None
    ]
    if record_differences:
        first = min(record_differences, key=lambda difference: difference["step"])
        result.update(status=first["kind"], first_difference=first)
        return result

    for stream, detail in result["streams"].items():
        difference = detail["first_byte_difference"]
        if difference is not None:
            result.update(
                status="serialization_only",
                first_difference={"stream": stream, "kind": "serialization_only", **difference},
            )
            return result
    result["status"] = "byte_equal"
    return result


def main(argv=None):
    try:
        result = compare(arguments(argv))
    except InvalidInput as error:
        result = {
            "status": "invalid_input", "steps": None, "first_difference": None, "streams": {},
            "errors": [{"side": "both", "stream": "arguments", **error.detail}],
        }
    print(json.dumps(result, ensure_ascii=True, separators=(",", ":")))
    return {"byte_equal": 0, "invalid_input": 2}.get(result["status"], 1)


if __name__ == "__main__":
    raise SystemExit(main())
