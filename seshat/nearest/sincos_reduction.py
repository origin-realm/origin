"""Generate certified huge binary64 inputs near a multiple of pi/2."""

import argparse
import sys
from fractions import Fraction
from functools import cache


MIN_EXPONENT = 768
MAX_EXPONENT = 1023
COUNT = 2 * (MAX_EXPONENT - MIN_EXPONENT + 1)
LEADING_BIT = 1 << 52
SIGN = 1 << 63
ONE = 0x3FF0000000000000
PI_BITS = 1300
PI_SCALE = 1 << PI_BITS
HALF_PI_SCALE = 2 * PI_SCALE


def _atan_bounds(base):
    """Return integer bounds for 2**PI_BITS * atan(1/base)."""
    low, high = 0, 0
    power = base
    index = 0
    while True:
        term = PI_SCALE // ((2 * index + 1) * power)
        if term == 0:
            # The alternating remainder has the next term's sign and
            # magnitude less than one scaled unit.
            return (low - 1, high) if index & 1 else (low, high + 1)
        if index & 1:
            low -= term + 1
            high -= term
        else:
            low += term
            high += term + 1
        index += 1
        power *= base * base


@cache
def half_pi_bounds():
    """Return integer bounds for HALF_PI_SCALE * (pi/2)."""
    a_low, a_high = _atan_bounds(5)
    b_low, b_high = _atan_bounds(239)
    return 16 * a_low - 4 * b_high, 16 * a_high - 4 * b_low


def _significand(scaled_unit, center):
    # Search convergent denominators of the fractional phase advance for
    # one unit in the significand. Try the smallest multiple in the binade.
    dividend, divisor = scaled_unit % center, center
    previous, current = 1, 0
    best = None
    while divisor:
        coefficient, remainder = divmod(dividend, divisor)
        denominator = coefficient * current + previous
        if denominator >= 2 * LEADING_BIT:
            break
        multiplier = (LEADING_BIT + denominator - 1) // denominator
        significand = multiplier * denominator
        scaled = significand * scaled_unit
        multiple = (scaled + center // 2) // center
        score = (abs(scaled - multiple * center), significand, multiple)
        if best is None or score < best:
            best = score
        previous, current = current, denominator
        dividend, divisor = divisor, remainder
    _, significand, multiple = best
    return significand, multiple


@cache
def reduction(exponent):
    """For one positive binade, return (word, multiple, low, high)."""
    if type(exponent) is not int or not MIN_EXPONENT <= exponent <= MAX_EXPONENT:
        raise ValueError(f"exponent must be in {MIN_EXPONENT}..{MAX_EXPONENT}")
    pi_low, pi_high = half_pi_bounds()
    center = (pi_low + pi_high) // 2
    scaled_unit = HALF_PI_SCALE << (exponent - 52)
    significand, multiple = _significand(scaled_unit, center)
    scaled = significand * scaled_unit
    low = Fraction(scaled - multiple * pi_high, HALF_PI_SCALE)
    high = Fraction(scaled - multiple * pi_low, HALF_PI_SCALE)
    limit = Fraction(1, 1 << 43)
    if not (-limit < low <= high < limit and (low > 0 or high < 0)):
        raise ArithmeticError(f"index exponent {exponent}: small nonzero remainder not certified")
    word = ((exponent + 1023) << 52) | (significand - LEADING_BIT)
    return word, multiple, low, high


def _sine_endpoint(value):
    square = value * value
    sum3 = value * (1 - square / 6 + square * square / 120)
    error = abs(value) * square**3 / 5040
    return sum3 - error, sum3 + error


def _round_normal(value):
    magnitude = abs(value)
    exponent = magnitude.numerator.bit_length() - magnitude.denominator.bit_length()
    if magnitude < Fraction(2) ** exponent:
        exponent -= 1
    if not -1022 <= exponent <= 0:
        raise ArithmeticError("outside the proof's normal result range")
    significand = round(magnitude * (1 << (52 - exponent)))
    # Adding allows a carry into the next binade.
    word = ((exponent + 1023) << 52) + significand - LEADING_BIT
    return word | (SIGN if value < 0 else 0)


def _outputs(multiple, low, high):
    # sin is increasing on the certified interval. The cosine bound
    # 1 - r*r/2 <= cos(r) <= 1 rounds to +1 for abs(r) < 2**-43.
    sin_low, _ = _sine_endpoint(low)
    _, sin_high = _sine_endpoint(high)
    sine = _round_normal(sin_low)
    if sine != _round_normal(sin_high):
        raise ArithmeticError("binary64 sine last bit not certified")
    return ((sine, ONE), (ONE, sine ^ SIGN), (sine ^ SIGN, ONE ^ SIGN), (ONE ^ SIGN, sine))[multiple % 4]


def words(index):
    """Return the input, sine, and cosine words for a zero-based index."""
    if type(index) is not int or not 0 <= index < COUNT:
        raise ValueError(f"index must be in 0..{COUNT - 1}")
    input_word, multiple, low, high = reduction(MIN_EXPONENT + index // 2)
    sine, cosine = _outputs(multiple, low, high)
    if index & 1:
        return input_word ^ SIGN, sine ^ SIGN, cosine
    return input_word, sine, cosine


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--start", type=int, default=0, help="first index, inclusive")
    parser.add_argument("--count", type=int, default=8, help="number of consecutive rows")
    args = parser.parse_args()
    if args.start < 0 or args.count < 1 or args.start + args.count > COUNT:
        parser.error(f"request a nonempty slice within 0..{COUNT - 1}")
    for index in range(args.start, args.start + args.count):
        row = " ".join(f"{word:016x}" for word in words(index))
        sys.stdout.buffer.write(row.encode("ascii") + b"\n")


if __name__ == "__main__":
    main()
