"""Recompute and certify nearest-package binary64 reference words with MPFR."""

import argparse
import gzip
import hashlib
import operator
import re
import sys
from fractions import Fraction
from pathlib import Path

import gmpy2 as mp


SIGN = 1 << 63
INF = 0x7FF0000000000000
NAN = 0x7FF8000000000000
MASK = (1 << 64) - 1
ONE = 0x3FF0000000000000
PRECISIONS = (192, 384, 768, 1536, 3072, 6144)
OPERATIONS = {
    "acos": (1, (mp.acos,)),
    "asin": (1, (mp.asin,)),
    "atan2": (2, (mp.atan2,)),
    "cbrt": (1, (mp.cbrt,)),
    "cos": (1, (mp.cos,)),
    "exp": (1, (mp.exp,)),
    "expm1": (1, (mp.expm1,)),
    "fma": (3, (mp.fma,)),
    "hypot": (2, (mp.hypot,)),
    "log": (1, (mp.log,)),
    "log10": (1, (mp.log10,)),
    "log1p": (1, (mp.log1p,)),
    "muladd": (3, (operator.mul, operator.add)),
    "pow": (2, (operator.pow,)),
    "sin": (1, (mp.sin,)),
    "sincos": (1, (mp.sin, mp.cos)),
    "sqrt": (1, (mp.sqrt,)),
    "tanh": (1, (mp.tanh,)),
}
HEX_WORD = re.compile(rb"[0-9a-fA-F]{16}")


class CertificationError(ArithmeticError):
    """The binary64 computation could not be certified."""


def mp_value(word):
    """Import an exact binary64 word without using the host float path."""
    exponent = (word >> 52) & 0x7FF
    fraction = word & ((1 << 52) - 1)
    sign = "-" if word & SIGN else ""
    if exponent == 0x7FF:
        return mp.mpfr("nan" if fraction else sign + "inf")
    if not exponent and not fraction:
        return mp.mpfr(sign + "0")
    if exponent:
        fraction |= 1 << 52
    power = exponent - 1075 if exponent else -1074
    return mp.mul_2exp(mp.mpfr(-fraction if sign else fraction), power)


def _ieee_word(value):
    # The direct result must already be binary64. Reject any conversion
    # that would hide a second rounding, including underflow or overflow.
    word = rounded_word(value)
    if not mp.is_nan(value) and value != mp_value(word):
        raise CertificationError("direct MPFR result is not exactly representable in binary64")
    return word


def rounded_word(value):
    """Round an MPFR bound to binary64 via integer arithmetic, not MPFR."""
    if mp.is_nan(value):
        return NAN
    sign = SIGN if mp.is_signed(value) else 0
    if mp.is_infinite(value):
        return sign | INF
    if mp.is_zero(value):
        return sign

    mantissa, exponent = value.as_mantissa_exp()
    mantissa = abs(int(mantissa))
    exponent = int(exponent)
    binary_exponent = mantissa.bit_length() - 1 + exponent
    if binary_exponent > 1023:
        return sign | INF
    if binary_exponent < -1075:
        return sign

    unit_exponent = max(binary_exponent - 52, -1074)
    shift = unit_exponent - exponent
    if shift > 0:
        unit = 1 << shift
        significand, remainder = divmod(mantissa, unit)
        if 2 * remainder > unit or (2 * remainder == unit and significand & 1):
            significand += 1
    else:
        significand = mantissa << -shift
    if unit_exponent == -1074:
        return sign | significand
    # Adding rather than OR-ing also handles a carry into the next exponent.
    exponent_field = (binary_exponent + 1023) << 52
    return sign | (exponent_field + significand - (1 << 52))


def certified_step(function, inputs):
    """Return (word, lower bound, upper bound) for one rounding step."""
    with mp.ieee(64):
        direct = _ieee_word(function(*(mp_value(word) for word in inputs)))

    # The wide exponent range keeps all binary64 operands and the small
    # residuals of fused cancellation exact on input. If MPFR saturates far
    # outside binary64, the appropriate outward bound still rounds correctly.
    for precision in PRECISIONS:
        with mp.context(precision=precision, round=mp.RoundDown):
            low = function(*(mp_value(word) for word in inputs))
        with mp.context(precision=precision, round=mp.RoundUp):
            high = function(*(mp_value(word) for word in inputs))
        lower_word, upper_word = rounded_word(low), rounded_word(high)
        if lower_word != upper_word:
            if mp.is_zero(low) and mp.is_zero(high) and direct in (0, SIGN):
                # Exact cancellation has -0 toward -infinity and +0 toward
                # +infinity. IEEE nearest supplies the exact-zero sign.
                return direct, low, high
            continue
        if direct != lower_word:
            raise CertificationError(
                f"{function.__name__}: binary64 {direct:016x} differs from "
                f"the certified {precision}-bit result {lower_word:016x}"
            )
        return direct, low, high
    raise CertificationError(
        f"{function.__name__}: bounds do not agree through {PRECISIONS[-1]} bits"
    )


def _steps(operation, inputs):
    arity, functions = OPERATIONS[operation]
    if len(inputs) != arity or any(type(word) is not int or not 0 <= word <= MASK
                                   for word in inputs):
        raise ValueError(f"{operation} requires {arity} unsigned binary64 words")
    if operation == "muladd":
        product = certified_step(functions[0], inputs[:2])
        return product, certified_step(functions[1], (product[0], inputs[2]))
    return tuple(certified_step(function, inputs) for function in functions)


def answer(operation, *inputs):
    """Return result words as a tuple of integers in the reference-file order."""
    steps = _steps(operation, inputs)
    if operation == "muladd":
        return (steps[-1][0],)
    return tuple(step[0] for step in steps)


def _word_bytes(words):
    return (" ".join(f"{word:016x}" for word in words) + "\n").encode("ascii")


def _parse_words(fields):
    if any(not HEX_WORD.fullmatch(field) for field in fields):
        raise ValueError("each word must have 16 hexadecimal digits")
    return tuple(int(field, 16) for field in fields)


def _rows(path, operation, limit, compare):
    arity, functions = OPERATIONS[operation]
    outputs = 1 if operation == "muladd" else len(functions)
    count = 0
    with gzip.open(path, "rb") as source:
        while limit is None or count < limit:
            row = source.readline(17 * (arity + outputs) + 1)
            if not row:
                break
            count += 1
            try:
                fields = row[:-1].split(b" ")
                columns = (arity + outputs,) if compare else (arity, arity + outputs)
                if not row.endswith(b"\n") or len(fields) not in columns:
                    raise ValueError("wrong column count, separator or line ending")
                inputs = _parse_words(fields[:arity])
                result = answer(operation, *inputs)
                if compare:
                    expected = _parse_words(fields[arity:])
                    for index, (old, new) in enumerate(zip(expected, result), 1):
                        if old != new:
                            raise CertificationError(
                                f"output {index}: stored {old:016x}, recomputed {new:016x}"
                            )
            except (ValueError, CertificationError) as error:
                raise type(error)(f"{path}:{count}: {error}") from error
            yield _word_bytes(inputs + result)
    if count == 0 or (limit is not None and count != limit):
        raise ValueError(f"{path}: expected {limit or 'at least one'} rows, got {count}")


def check(directory, rows):
    """Certify and compare the first N rows of every gzip member."""
    count = 0
    for operation in OPERATIONS:
        path = directory / f"{operation}.txt.gz"
        for _ in _rows(path, operation, rows, compare=True):
            count += 1
    return count


def _write_set(directory, rows_for):
    directory.mkdir()  # Exclusive: never write into a pre-existing directory.
    text_sums, gzip_sums = [], []
    for operation in OPERATIONS:
        name = f"{operation}.txt"
        path = directory / f"{name}.gz"
        content = hashlib.sha256()
        with path.open("xb") as raw, gzip.GzipFile(
            filename="", fileobj=raw, mode="wb", mtime=0, compresslevel=6
        ) as archive:
            for row in rows_for(operation):
                archive.write(row)
                content.update(row)
        container = hashlib.sha256()
        with path.open("rb") as raw:
            for block in iter(lambda: raw.read(1 << 16), b""):
                container.update(block)
        text_sums.append(f"{content.hexdigest()}  {name}\n")
        gzip_sums.append(f"{container.hexdigest()}  {name}.gz\n")
    for name, sums in (("SHA256SUMS", text_sums), ("SHA256SUMS.gzip", gzip_sums)):
        with (directory / name).open("xb") as manifest:
            manifest.write("".join(sums).encode("ascii"))


def regenerate(source, destination, rows=None):
    """Write certified answers from inputs; ignore any supplied answer columns."""
    _write_set(destination, lambda op: _rows(source / f"{op}.txt.gz", op, rows, False))


def _bisect_words(low, high, above):
    """Find the two adjacent indices bracketing a monotone crossing."""
    if above(low) or not above(high):
        raise ValueError("midpoint search target is outside the bracket")
    while high - low > 1:
        middle = (low + high) // 2
        if above(middle):
            high = middle
        else:
            low = middle
    return low, high


def _near_identity(operation, index):
    # Work within one binade. f(x) - x, in input ulps, crosses the
    # half-integers at which f(x) is also near an output midpoint.
    quadratic = operation in ("expm1", "log1p")
    if index < 32:
        exponent = -47 if quadratic else -21
    else:
        exponent = -33 if quadratic else -17
    first = (exponent + 1023) << 52
    ulp = mp.mul_2exp(mp.mpfr(1), exponent - 52)
    function = OPERATIONS[operation][1][0]
    tail = (mp.mpfr(1),) if operation == "atan2" else ()

    def distance(word):
        x = mp_value(word)
        return abs(function(x, *tail) - x) / ulp

    target = mp.floor(distance(first) + mp.mpfr("0.5")) + mp.mpfr("0.5") + index
    candidates = _bisect_words(first, first + (1 << 52) - 1,
                               lambda word: distance(word) >= target)
    if operation == "atan2":
        return [(word, ONE) for word in candidates]
    return [(word,) for word in candidates]


def _logs(operation, index):
    # Near f'(x) = 3/4 or 1/4, one input ulp changes f by almost
    # exactly 3 or 2 output ulps. Remove that integral slope and find
    # where the decreasing residual crosses an output midpoint.
    function = OPERATIONS[operation][1][0]
    if operation == "log":
        anchor, slope, exponent = mp.mpfr(4) / 3, 3, -54
    else:
        anchor, slope, exponent = 4 / mp.log(10), 2, -55
    first = rounded_word(anchor) + 1
    unit = mp.mul_2exp(mp.mpfr(1), exponent)

    def residual(step):
        return function(mp_value(first + step)) / unit - step * slope

    target = mp.floor(residual(0) - mp.mpfr("0.5")) + mp.mpfr("0.5") - index
    return [(first + step,) for step in _bisect_words(
        0, 1 << 36, lambda step: residual(step) <= target
    )]


def _cubes(index, unit):
    # For an output midpoint m = 1 + t, inverse x = m**3 is near
    # the input lattice when 3*t*t + t**3 is a half-integer in ulps.
    def delta(step):
        return (step + mp.mpfr("0.5")) * unit

    def nonlinear(step):
        t = delta(step)
        return t * t * (3 + t) / unit

    steps = _bisect_words(0, 1 << 34,
                          lambda step: nonlinear(step) >= index + mp.mpfr("0.5"))
    return [(rounded_word((1 + delta(step)) ** 3),) for step in steps]


def _near_midpoint(operation, index):
    """Find candidates by inverse functions or near-integral slopes."""
    with mp.context(precision=256):
        unit = mp.mul_2exp(mp.mpfr(1), -52)
        if operation == "sqrt":
            return [(ONE + 2 * index + 1,)]
        if operation in ("fma", "muladd"):
            perturbation = 1 if index & 1 else SIGN | 1
            return [(ONE + 2 * index + 1, 0x3FF8000000000000, perturbation)]
        if operation == "cbrt":
            return _cubes(index, unit)
        if operation in ("log", "log10"):
            return _logs(operation, index)
        if operation in ("sin", "asin", "tanh", "atan2", "expm1", "log1p"):
            return _near_identity(operation, index)
        if operation in ("cos", "sincos"):
            midpoint = 1 - (2 * index + 1) * unit / 4
            return [(rounded_word(mp.acos(midpoint)),)]
        if operation == "acos":
            word = rounded_word(mp.const_pi() / 2) - 1 - index
            midpoint = (mp_value(word) + mp_value(word + 1)) / 2
            return [(rounded_word(mp.cos(midpoint)),)]
        midpoint = 1 + (2 * index + 1) * unit / 2
        if operation == "exp":
            return [(rounded_word(mp.log(midpoint)),)]
        if operation == "pow":
            return [(0x4000000000000000, rounded_word(mp.log2(midpoint)))]
        if operation == "hypot":
            return [(ONE, rounded_word(mp.sqrt(midpoint * midpoint - 1)))]
    raise ValueError(f"no midpoint construction for {operation}")


def _fraction(value):
    numerator, denominator = value.as_integer_ratio()
    return Fraction(int(numerator), int(denominator))


def _midpoint_distance(step):
    """Enclose distance to the nearest rounding midpoint, in local ulps."""
    word, low, high = step
    # Work with magnitudes: nearest-even and distances are symmetric in sign.
    low, high = _fraction(low), _fraction(high)
    if word & SIGN:
        low, high = -high, -low
    word &= ~SIGN
    with mp.ieee(64):
        center = _fraction(mp_value(word))
        neighbors = [_fraction(mp_value(word - 1)), _fraction(mp_value(word + 1))]
    distances = []
    for neighbor in neighbors:
        midpoint = (center + neighbor) / 2
        gap = abs(neighbor - center)
        minimum = max(low - midpoint, midpoint - high, 0)
        maximum = max(abs(low - midpoint), abs(high - midpoint))
        distances.append((minimum / gap, maximum / gap))
    return tuple(min(values) for values in zip(*distances))


def hard(directory, count, metrics):
    """Write newly constructed hard inputs and report certified distances."""
    print("operation\tinputs\tstage\tdistance_ulp_low\tdistance_ulp_high", file=metrics)

    def rows(operation):
        stage = {"muladd": "product", "sincos": "cosine"}.get(operation, "result")
        stage_index = int(operation == "sincos")
        seen = set()
        for index in range(count):
            candidates = []
            for inputs in _near_midpoint(operation, index):
                steps = _steps(operation, inputs)
                low, high = _midpoint_distance(steps[stage_index])
                candidates.append((high, low, inputs, steps))
            high, low, inputs, steps = min(candidates, key=lambda candidate: candidate[:3])
            if inputs in seen:
                raise CertificationError(f"{operation}: repeated constructed input")
            seen.add(inputs)
            # Report exact dyadic/rational endpoints rather than rounding the
            # reported enclosure inward when formatting a decimal number.
            words = _word_bytes(inputs).decode("ascii").strip()
            print(f"{operation}\t{words}\t{stage}\t{low}\t{high}", file=metrics)
            if operation == "muladd":
                steps = steps[-1:]
            yield _word_bytes(inputs + tuple(step[0] for step in steps))

    _write_set(directory, rows)


def _positive_int(value):
    result = int(value)
    if result < 1:
        raise argparse.ArgumentTypeError("expected a positive integer")
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    evaluate = commands.add_parser("eval", help="certify one input tuple")
    evaluate.add_argument("operation", choices=OPERATIONS)
    evaluate.add_argument("inputs", nargs="+")
    sample = commands.add_parser("check", help="compare prefixes of existing answers")
    sample.add_argument("source", type=Path)
    sample.add_argument("--rows", type=_positive_int, default=16)
    generate = commands.add_parser("regenerate", help="compute answers from inputs")
    generate.add_argument("source", type=Path)
    generate.add_argument("destination", type=Path)
    generate.add_argument("--rows", type=_positive_int)
    construct = commands.add_parser("hard", help="construct a fresh set without a corpus")
    construct.add_argument("destination", type=Path)
    construct.add_argument("--rows", type=_positive_int, default=8, metavar="1..100000")
    args = parser.parse_args()
    if args.command == "hard" and args.rows > 100_000:
        parser.error("hard accepts at most 100000 rows per operation")
    try:
        if args.command == "eval":
            inputs = _parse_words([value.encode("ascii") for value in args.inputs])
            sys.stdout.buffer.write(_word_bytes(inputs + answer(args.operation, *inputs)))
        elif args.command == "check":
            print(f"Certified {check(args.source, args.rows)} rows in {len(OPERATIONS)} files.")
        elif args.command == "regenerate":
            regenerate(args.source, args.destination, args.rows)
        else:
            hard(args.destination, args.rows, sys.stdout)
    except (ValueError, ArithmeticError, OSError, EOFError) as error:
        parser.exit(1, f"{error}\n")


if __name__ == "__main__":
    main()

