"""Emit selected deep binary64 midpoint cases using only exact integers."""

import argparse
from math import isqrt
import sys


LIMIT = 100_000
ONE = 0x3FF0000000000000
SIGN = 1 << 63
OPERATIONS = ("atan2", "hypot", "pow", "fma", "muladd")


def words(operation, index):
    """Return input words followed by the proved nearest-even result."""
    if not 0 <= index < LIMIT:
        raise ValueError(f"index must be in 0..{LIMIT - 1}")
    odd = index & 1

    if operation == "atan2":
        return 2 * index + 1, 0x4000000000000000, index

    if operation == "hypot":
        target = (4 * index + 1) << 50
        k = isqrt(target)
        if k * k == target or odd:
            k += 1
        x = ONE + 2 * k + index
        y = (997 << 52) + k
        return x, y, x + (k * k > target)

    if operation == "pow":
        x = ONE - (2 * index + 1)
        return x, x | SIGN, ONE + index

    if operation in ("fma", "muladd"):
        a = 0x7FE0000000000000 + 2 * index + 1
        b = 0x3FF8000000000000
        c = 1 if odd else SIGN | 1
        lower = 0x7FE8000000000000 + 3 * index + 1
        answer = lower + (odd if operation == "fma" else 1 - odd)
        return a, b, c, answer

    raise ValueError(f"unknown operation: {operation}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("operation", choices=OPERATIONS)
    parser.add_argument("--start", type=int, default=0, help="first index, inclusive")
    parser.add_argument("--count", type=int, default=8, help="number of consecutive rows")
    args = parser.parse_args()
    if args.start < 0 or args.count < 1 or args.start + args.count > LIMIT:
        parser.error(f"request a nonempty slice within 0..{LIMIT - 1}")
    for index in range(args.start, args.start + args.count):
        row = " ".join(f"{word:016x}" for word in words(args.operation, index))
        sys.stdout.buffer.write(row.encode("ascii") + b"\n")


if __name__ == "__main__":
    main()

