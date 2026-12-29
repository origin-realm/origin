"""Read and write canonical origin.run.admit/1 requests; no transport."""

import json
import sys


VERSION = "origin.run.admit/1"
_IDENTIFIERS = ("idempotency_key", "run_id", "verb_id", "world_id")
_FIELDS = ("v", "target_moment", "args", *_IDENTIFIERS)
_MAX_SAFE_INTEGER = 9007199254740991
_MAX_COUNTER = "18446744073709551615"


class AdmissionError(ValueError):
    """The input is not a valid Admit request; messages omit input values."""


class _Number:
    __slots__ = ("token",)

    def __init__(self, token):
        self.token = token


def _exact_integer(token, location):
    coefficient, marker, exponent = token.partition("e")
    if not marker:
        coefficient, _, exponent = token.partition("E")
    negative = coefficient.startswith("-")
    if negative:
        coefficient = coefficient[1:]
    whole, _, fraction = coefficient.partition(".")
    digits = (whole + fraction).lstrip("0")
    if not digits:
        return 0

    significant = digits.rstrip("0")
    zeros = len(digits) - len(significant) - len(fraction)
    error = f"{location}: expected an exact safe integer"
    if exponent:
        # A larger shift cannot fit a nonzero coefficient. Compare significant
        # exponent digits before converting, and do not expand the exponent.
        magnitude = exponent.lstrip("+-").lstrip("0")
        limit = str(len(coefficient) + 16)
        if len(magnitude) > len(limit) or (
            len(magnitude) == len(limit) and magnitude > limit
        ):
            raise AdmissionError(error)
        shift = int(magnitude or "0")
        zeros += -shift if exponent.startswith("-") else shift
    if zeros < 0 or len(significant) + zeros > 16:
        raise AdmissionError(error)
    value = int(significant) * 10**zeros
    if value > _MAX_SAFE_INTEGER:
        raise AdmissionError(error)
    return -value if negative else value


def _unique_object(pairs):
    value = {}
    for key, member in pairs:
        if key in value:
            raise AdmissionError("duplicate JSON property name")
        value[key] = member
    return value


def _reject_constant(_token):
    raise AdmissionError("nonfinite JSON number")


def _validate_text(value, location):
    try:
        value.encode("utf-8")
    except UnicodeEncodeError:
        raise AdmissionError(f"{location}: unpaired Unicode surrogate") from None


def _validate_args(args, *, from_wire):
    if type(args) is not dict:
        raise AdmissionError("args: expected an object")
    normalized = {}
    for index, (key, value) in enumerate(args.items(), start=1):
        location = f"args member {index}"
        if type(key) is not str:
            raise AdmissionError(f"{location}: expected a string name")
        _validate_text(key, f"{location} name")
        if from_wire and type(value) is _Number:
            value = _exact_integer(value.token, location)
        if type(value) is str:
            _validate_text(value, location)
        elif type(value) is int:
            if not -_MAX_SAFE_INTEGER <= value <= _MAX_SAFE_INTEGER:
                raise AdmissionError(f"{location}: expected an exact safe integer")
        elif type(value) is not bool:
            raise AdmissionError(f"{location}: expected an integer, boolean or string")
        normalized[key] = value
    return normalized


def _validate_request(request, *, from_wire=False):
    if type(request) is not dict:
        raise AdmissionError("request: expected an object")
    if any(type(key) is not str for key in request):
        raise AdmissionError("request: expected string field names")
    for field in _FIELDS:
        if field not in request:
            raise AdmissionError(f"{field}: missing required field")
    if len(request) != len(_FIELDS):
        raise AdmissionError("request: unexpected field")
    if type(request["v"]) is not str or request["v"] != VERSION:
        raise AdmissionError("v: expected origin.run.admit/1")
    for field in _IDENTIFIERS:
        value = request[field]
        if type(value) is not str or not value:
            raise AdmissionError(f"{field}: expected a nonempty string")
        _validate_text(value, field)
    counter = request["target_moment"]
    if (
        type(counter) is not str
        or not 1 <= len(counter) <= len(_MAX_COUNTER)
        or not counter.isascii()
        or not counter.isdecimal()
        or (len(counter) > 1 and counter.startswith("0"))
        or (len(counter) == len(_MAX_COUNTER) and counter > _MAX_COUNTER)
    ):
        raise AdmissionError("target_moment: expected a normalized uint64 string")
    result = dict(request)
    result["args"] = _validate_args(request["args"], from_wire=from_wire)
    return result


def build_request(*, world_id, run_id, target_moment, idempotency_key, verb_id, args) -> dict:
    """Build a validated request from Python fields; copy the argument dict."""
    return _validate_request({
        "v": VERSION,
        "world_id": world_id,
        "run_id": run_id,
        "target_moment": target_moment,
        "idempotency_key": idempotency_key,
        "verb_id": verb_id,
        "args": args,
    })


def decode_request(raw: bytes) -> dict:
    """Read original UTF-8 JSON bytes and return a validated request dict."""
    if type(raw) is not bytes:
        raise AdmissionError("request: expected original JSON bytes")
    try:
        source = raw.decode("utf-8")
    except UnicodeDecodeError:
        raise AdmissionError("request: invalid UTF-8") from None
    try:
        request = json.loads(
            source,
            object_pairs_hook=_unique_object,
            parse_int=_Number,
            parse_float=_Number,
            parse_constant=_reject_constant,
        )
    except json.JSONDecodeError as error:
        raise AdmissionError(
            f"invalid JSON at line {error.lineno}, column {error.colno}"
        ) from None
    except RecursionError:
        raise AdmissionError("request: JSON is nested too deeply") from None
    return _validate_request(request, from_wire=True)


def _utf16_order(value):
    return {key: value[key] for key in sorted(value, key=lambda key: key.encode("utf-16-be"))}


def _serialize(request):
    ordered = _utf16_order(request)
    ordered["args"] = _utf16_order(request["args"])
    return json.dumps(ordered, ensure_ascii=False, separators=(",", ":")).encode("utf-8")


def encode_request(request: dict) -> bytes:
    """Validate a Python request dict and write canonical UTF-8 bytes."""
    return _serialize(_validate_request(request))


def canonicalize_request(raw: bytes) -> bytes:
    """Validate original request bytes and return their canonical encoding."""
    return _serialize(decode_request(raw))


def _main():
    try:
        if len(sys.argv) != 1:
            raise AdmissionError("expected one JSON request on stdin and no arguments")
        result = canonicalize_request(sys.stdin.buffer.read())
    except AdmissionError as error:
        print(f"admit: {error}", file=sys.stderr)
        return 2
    sys.stdout.buffer.write(result)
    return 0


if __name__ == "__main__":
    raise SystemExit(_main())
