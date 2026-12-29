"""Emit exact binary64 log1p midpoint cases using only integers."""

import argparse
import sys


LIMIT = 100_000
SIGN = 1 << 63
LEADING_BIT = 1 << 52
# The three offset blocks each enumerate four signed cases per magnitude.
OFFSET_BLOCKS = ((82_048, 3), (94_048, 9), (LIMIT, 15))


def _parameters(index):
    sign = -1 if index & 1 else 1
    if index < 2_048:
        return sign, 6 * (index // 2) + 3, 0

    start = 2_048
    for stop, center in OFFSET_BLOCKS:
        if index < stop:
            offset = (index - start) // 4 + 1
            if index & 2:
                offset = -offset
            return sign, center, offset
        start = stop
    raise ValueError("index must be in 0..99999")


def _word(units, binade):
    sign = SIGN if units < 0 else 0
    fraction = abs(units) - LEADING_BIT
    return sign | ((binade + 1023) << 52) | fraction


def words(index):
    """Return (input_word, answer_word) for a zero-based index in 0..99999."""
    if type(index) is not int or not 0 <= index < LIMIT:
        raise ValueError("index must be an integer in 0..99999")

    sign, center, offset = _parameters(index)
    width = center.bit_length() - 1
    binade = 2 * width - 52
    magnitude = center << (52 - width)
    origin = sign * magnitude
    square = center * center // 3
    input_units = origin + square + offset
    lower = origin - (square + 1) // 2 + offset
    choose_upper = offset == 0 or sign * offset < 0
    return _word(input_units, binade), _word(lower + choose_upper, binade)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--start", type=int, default=0, help="first index, inclusive")
    parser.add_argument("--count", type=int, default=8, help="number of consecutive rows")
    args = parser.parse_args()
    if args.start < 0 or args.count < 1 or args.start + args.count > LIMIT:
        parser.error("request a nonempty slice within 0..99999")
    for index in range(args.start, args.start + args.count):
        input_word, answer_word = words(index)
        sys.stdout.buffer.write(f"{input_word:016x} {answer_word:016x}\n".encode("ascii"))


if __name__ == "__main__":
    main()

