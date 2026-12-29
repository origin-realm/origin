"""Explicitly refetch the three public CORe message ranges and compare to the saved case."""
import argparse
import csv
import io
import json

from check import exact_scores, read_case
from core_monthly import fetch_month, grid_weights, remap, sha256


def csv_pin(header, matrix):
    output = io.StringIO(newline="")
    writer = csv.writer(output, lineterminator="\n")
    writer.writerow(("row", "col", header))
    for row, cells in enumerate(matrix):
        writer.writerows((row, col, value) for col, value in enumerate(cells))
    return sha256(output.getvalue().encode("ascii"))


def measure(areas, reference, a, b):
    totals = []
    for i, (area, target, left, right) in enumerate(zip(areas, reference, a, b)):
        south = -90_000 + 5_000 * i
        totals.append({
            "south_millideg": south,
            "north_millideg": south + 5_000,
            "area_m2": str(sum(area)),
            "a_absolute_error_mk_m2": str(sum(w * abs(x - r) for w, x, r in zip(area, left, target))),
            "b_absolute_error_mk_m2": str(sum(w * abs(y - r) for w, y, r in zip(area, right, target))),
        })
    return totals


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--fetch", action="store_true", help="Allow these limited public HTTPS GET requests")
    if not parser.parse_args().fetch:
        parser.error("Fetch is opt-in. Pass --fetch or use check.py for offline checks.")

    case = read_case()
    areas, lat, lon = grid_weights()
    sources, fields = {}, {}
    for year in (2020, 2021, 2022):
        kelvin, product = fetch_month(year)
        expected = case["source_messages"][str(year)]
        sources[str(year)] = {
            "message_sha256": product["sha256"],
            "message_matches": product["sha256"] == expected["sha256"],
            "range_matches": product["range"] == expected["range"],
            "index_matches": product["index_sha256"] == expected["index_sha256"],
        }
        fields[year] = remap(kelvin, lat, lon)

    a, b, reference = (fields[year] for year in (2020, 2021, 2022))
    evidence = case["evidence"]
    csv_fingerprints = {
        "areas": csv_pin("area_m2", areas),
        "reference": csv_pin("temperature_mk", reference),
        "candidate_a": csv_pin("temperature_mk", a),
        "candidate_b": csv_pin("temperature_mk", b),
    }
    expected_fingerprints = {
        "areas": evidence["areas_sha256"],
        "reference": evidence["reference_sha256"],
        "candidate_a": evidence["candidate_a"]["sha256"],
        "candidate_b": evidence["candidate_b"]["sha256"],
    }
    bands = measure(areas, reference, a, b)
    scores = exact_scores(bands)
    csv_match = csv_fingerprints == expected_fingerprints
    band_match = bands == evidence["bands"]
    score_match = scores == case["exact_mae_mk"]
    matches = all(item["message_matches"] for item in sources.values()) and csv_match and band_match and score_match
    print(json.dumps({
        "status": "exact_reproduction" if matches else "drift",
        "source_messages": sources,
        "csv_sha256": csv_fingerprints,
        "all_csv_bytes_match": csv_match,
        "band_totals_match": band_match,
        "exact_scores_match": score_match,
        "current_scores_mk": scores,
    }, indent=2))
    return 0 if matches else 3


if __name__ == "__main__":
    raise SystemExit(main())
