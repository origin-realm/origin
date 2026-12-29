#!/usr/bin/env python3
"""Find exact temperature-analogue rankings under bounded band weights."""

import argparse
from dataclasses import dataclass
from decimal import Context, Decimal
from fractions import Fraction
import json
from pathlib import Path
import re
import sys


AREA_FIELD = "area_m2"
A_FIELD = "a_absolute_error_mk_m2"
B_FIELD = "b_absolute_error_mk_m2"
SOUTH_FIELD = "south_millideg"
NORTH_FIELD = "north_millideg"
BAND_FIELDS = {AREA_FIELD, A_FIELD, B_FIELD}
LATITUDE_FIELDS = {SOUTH_FIELD, NORTH_FIELD}
INTEGER_TEXT = re.compile(r"-?[0-9]+")
RATIO_TEXT = re.compile(r"[0-9]+/[0-9]+|[0-9]+(?:\.[0-9]+)?|\.[0-9]+")
APPROXIMATE = Context(prec=12)


@dataclass(frozen=True)
class Band:
    area: int
    a: int
    b: int

    @property
    def difference(self):
        return self.b - self.a


def unique_object(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError(f"duplicate JSON key {key!r}")
        result[key] = value
    return result


def reject_constant(token):
    raise ValueError(f"{token} is not a JSON number")


def parse_ratio(text):
    if not RATIO_TEXT.fullmatch(text):
        raise ValueError("ratio must be an integer, finite decimal, or fraction p/q")
    try:
        ratio = Fraction(text)
    except (ValueError, ZeroDivisionError):
        raise ValueError("ratio must be an integer, finite decimal, or fraction p/q") from None
    if ratio < 1:
        raise ValueError("ratio must be at least 1")
    return ratio


def read_integer(record, field, location):
    if field not in record:
        raise ValueError(f"{location} is missing {field!r}")
    value = record[field]
    if type(value) is int:
        return value
    if isinstance(value, str) and INTEGER_TEXT.fullmatch(value):
        return int(value)
    raise ValueError(f"{location}: {field} must be a decimal integer string or JSON integer")


def read_bands(document):
    if not isinstance(document, dict):
        raise ValueError("input must be a JSON object with evidence.bands or bands")
    if "evidence" in document:
        if "bands" in document:
            raise ValueError("ambiguous input: both evidence and top-level bands")
        evidence = document["evidence"]
        if not isinstance(evidence, dict) or "bands" not in evidence:
            raise ValueError("native input requires evidence.bands")
        rows = evidence["bands"]
        input_format = "native_evidence"
    elif document.keys() == {"bands"}:
        rows = document["bands"]
        input_format = "custom_bands"
    else:
        raise ValueError("custom input must contain only the top-level bands key")

    if not isinstance(rows, list) or not rows:
        raise ValueError("bands must be a nonempty array")
    native = input_format == "native_evidence"
    if native and len(rows) != 36:
        raise ValueError(f"native evidence requires 36 latitude bands; got {len(rows)}")

    bands = []
    previous_north = None
    for index, row in enumerate(rows):
        location = f"band {index + 1}"
        if not isinstance(row, dict):
            raise ValueError(f"{location} must be a JSON object")
        unknown = row.keys() - BAND_FIELDS - LATITUDE_FIELDS
        if unknown:
            raise ValueError(f"{location}: unexpected field {min(unknown)!r}")
        has_bounds = native or bool(row.keys() & LATITUDE_FIELDS)
        if index == 0:
            expect_bounds = has_bounds
        if has_bounds != expect_bounds:
            raise ValueError("include latitude bounds on every band or none")
        if has_bounds:
            south = read_integer(row, SOUTH_FIELD, location)
            north = read_integer(row, NORTH_FIELD, location)
            if not -90000 <= south < north <= 90000:
                raise ValueError(f"{location} has invalid latitude bounds")
            if native and (south != -90000 + 5000 * index or north != south + 5000):
                raise ValueError(f"{location} is not in native 5-degree south-to-north order")
            if previous_north is not None and south < previous_north:
                raise ValueError(f"{location} overlaps or is out of south-to-north order")
            previous_north = north

        area = read_integer(row, AREA_FIELD, location)
        a = read_integer(row, A_FIELD, location)
        b = read_integer(row, B_FIELD, location)
        if area <= 0:
            raise ValueError(f"{location}: area must be positive")
        if a < 0 or b < 0:
            raise ValueError(f"{location}: absolute error sums must be nonnegative")
        bands.append(Band(area, a, b))
    return input_format, bands


def approximate(value):
    return str(APPROXIMATE.divide(Decimal(value.numerator), Decimal(value.denominator)))


def winner(difference):
    if difference > 0:
        return "a"
    if difference < 0:
        return "b"
    return "tie"


def baseline(area, a, b):
    difference = Fraction(b - a, area)
    return {
        "a_mae_mk_exact": str(Fraction(a, area)),
        "b_mae_mk_exact": str(Fraction(b, area)),
        "b_minus_a_mk_exact": str(difference),
        "b_minus_a_mk_approx": approximate(difference),
        "winner": winner(difference),
    }


def endpoint(bands, order, area, difference, ratio, *, maximize):
    # For a chosen endpoint value x, each coefficient favors one bound
    # according to the sign of (band difference - x * band area).
    base_numerator = ratio.denominator * difference
    base_denominator = ratio.denominator * area
    step = ratio.numerator - ratio.denominator
    best = Fraction(difference, area)
    best_size = 0
    numerator = base_numerator
    denominator = base_denominator
    for size, index in enumerate(order, start=1):
        band = bands[index]
        numerator += step * band.difference
        denominator += step * band.area
        candidate = Fraction(numerator, denominator)
        if (maximize and candidate > best) or (not maximize and candidate < best):
            best = candidate
            best_size = size
    return {
        "b_minus_a_mk_exact": str(best),
        "b_minus_a_mk_approx": approximate(best),
        "high_weight_band_indices": sorted(index + 1 for index in order[:best_size]),
    }


def ranking(positive, negative, ratio):
    """Classify signs using the numerator extremes, not normalized extrema."""
    lower = positive * ratio.denominator - negative * ratio.numerator
    upper = positive * ratio.numerator - negative * ratio.denominator
    possible = []
    if upper > 0:
        possible.append("a")
    if lower <= 0 <= upper:
        possible.append("tie")
    if lower < 0:
        possible.append("b")

    if lower == upper == 0:
        status = "always_tied"
    elif positive == negative:
        status = "baseline_tie_breakable"
    elif lower < 0 < upper:
        status = "flip_possible"
    elif lower == 0 or upper == 0:
        status = "tie_possible"
    else:
        status = "strict"

    smaller = min(positive, negative)
    threshold = Fraction(max(positive, negative), smaller) if smaller else None
    return {
        "status": status,
        "possible_winners": possible,
        "critical": {
            "positive_mk_m2": str(positive),
            "negative_mk_m2": str(negative),
            "ratio_exact": str(threshold) if threshold is not None else None,
        },
    }


def analyze(input_format, bands, ratio):
    area = sum(band.area for band in bands)
    a = sum(band.a for band in bands)
    b = sum(band.b for band in bands)
    difference = b - a
    positive = sum(max(0, band.difference) for band in bands)
    negative = sum(max(0, -band.difference) for band in bands)
    order = sorted(range(len(bands)), key=lambda i: Fraction(bands[i].difference, bands[i].area))

    leave_one_out = []
    original = Fraction(difference, area)
    for index, band in enumerate(bands, start=1):
        remaining = None
        if len(bands) > 1:
            left_area = area - band.area
            left_difference = difference - band.difference
            shift = Fraction(left_difference, left_area) - original
            remaining = {
                "baseline": baseline(left_area, a - band.a, b - band.b),
                "b_minus_a_mk_change_exact": str(shift),
                "b_minus_a_mk_change_approx": approximate(shift),
                **ranking(positive - max(0, band.difference),
                          negative - max(0, -band.difference), ratio),
            }
        leave_one_out.append({"band_index": index, "remaining": remaining})

    return {
        "input_format": input_format,
        "band_count": len(bands),
        "ratio_exact": str(ratio),
        "baseline": baseline(area, a, b),
        "minimum": endpoint(bands, order, area, difference, ratio, maximize=False),
        "maximum": endpoint(bands, order[::-1], area, difference, ratio, maximize=True),
        **ranking(positive, negative, ratio),
        "leave_one_out": leave_one_out,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("input", help="UTF-8 case, replay, or bands JSON file; - for standard input")
    parser.add_argument("--ratio", required=True, metavar="R",
                        help="maximum band coefficient (>= 1), as an integer, decimal, or p/q")
    args = parser.parse_args()

    try:
        ratio = parse_ratio(args.ratio)
        if args.input == "-":
            data = sys.stdin.buffer.read().decode("utf-8-sig")
        else:
            data = Path(args.input).read_text(encoding="utf-8-sig")
        document = json.loads(data, object_pairs_hook=unique_object, parse_constant=reject_constant)
        input_format, bands = read_bands(document)
        result = analyze(input_format, bands, ratio)
    except (OSError, ValueError, RecursionError) as error:
        parser.exit(2, f"{parser.prog}: error: {error}\n")

    print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()
