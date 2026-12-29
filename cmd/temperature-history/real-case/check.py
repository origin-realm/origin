"""Check the saved inputs' exact statistics offline, with optional native replay."""
import argparse
from fractions import Fraction
import hashlib
import json
import math
from pathlib import Path
import subprocess

CASE_DIR = Path(__file__).resolve().parent


def read_case():
    return json.loads((CASE_DIR / "case.json").read_bytes())


def require(condition, message):
    if not condition:
        raise ValueError(message)


def exact_scores(bands):
    require(len(bands) == 36, "Expected 36 latitude bands")
    areas, left, right = [], [], []
    for index, band in enumerate(bands):
        south = -90_000 + 5_000 * index
        require((band["south_millideg"], band["north_millideg"]) == (south, south + 5_000),
                "Wrong latitude band")
        area = int(band["area_m2"])
        a = int(band["a_absolute_error_mk_m2"])
        b = int(band["b_absolute_error_mk_m2"])
        require(area > 0 and a >= 0 and b >= 0, "Invalid area or absolute-error sum")
        areas.append(area)
        left.append(a)
        right.append(b)

    def area_mae(errors):
        return Fraction(sum(errors), sum(areas))

    def equal_band_mae(errors):
        return sum(Fraction(error, area) for error, area in zip(errors, areas)) / len(areas)

    scores = {}
    for key, rule in (("area", area_mae), ("equal-bands", equal_band_mae)):
        a, b = rule(left), rule(right)
        delta = b - a
        winner = "a" if delta > 0 else "b" if delta < 0 else "tie"
        scores[key] = {"a_mk": str(a), "b_mk": str(b), "b_minus_a_mk": str(delta), "winner": winner}
    return scores


def verify_files(case):
    pins = case["history"]["file_sha256"]
    names = {f"{branch}/{name}" for branch in ("area", "equal-bands")
             for name in ("cut.json", "history.jsonl", "owner.lock")}
    require(set(pins) == names, "Incomplete saved history inventory")
    for name in sorted(names):
        data = (CASE_DIR / "histories" / name).read_bytes()
        require(hashlib.sha256(data).hexdigest() == pins[name], f"Changed history bytes: {name}")


def verify_native(case, tool, scores):
    result = subprocess.run(
        [str(tool), "replay", str(CASE_DIR / "histories/equal-bands"), "area"],
        capture_output=True, check=False, timeout=30,
    )
    if result.returncode:
        raise RuntimeError("Replay failed: " + result.stderr.decode("utf-8", errors="replace").strip())
    actual = json.loads(result.stdout)
    expected = case["history"]
    for key in ("fork_step", "common_prefix_root", "choice_change"):
        require(actual[key] == expected[key], f"Replay differs at {key}")
    require(actual["evidence"] == case["evidence"], "Replay used different measured evidence")
    for branch, method in (("original", "area"), ("alternative", "equal-bands")):
        outcome = actual[branch]
        require(outcome["step"] == 2 and outcome["weighting"] == method,
                f"Unexpected replay rule for {branch}")
        require(outcome["history_root"] == expected[f"{branch}_root"], f"Changed native {branch} root")
        decision, score = outcome["decision"], scores[method]
        require(Fraction(decision["b_minus_a_mae_mk_exact"]) == Fraction(score["b_minus_a_mk"])
                and decision["winner"] == score["winner"], f"Incorrect exact replay decision for {method}")
        for candidate in ("a", "b"):
            require(math.isclose(decision[f"{candidate}_mae_mk_approx"],
                                 float(Fraction(score[f"{candidate}_mk"])), rel_tol=0, abs_tol=1e-9),
                    f"Incorrect {candidate} MAE for {method}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tool", type=Path, help="Optional trusted temperature-history build for this platform")
    args = parser.parse_args()
    case = read_case()
    verify_files(case)
    scores = exact_scores(case["evidence"]["bands"])
    require(scores == case["exact_mae_mk"], "Exact offline scores disagree with the saved result")
    if args.tool:
        verify_native(case, args.tool.resolve(strict=True), scores)
        verify_files(case)
    for method, score in scores.items():
        print(f"{method}: A {float(Fraction(score['a_mk']) / 1000):.6f} K; "
              f"B {float(Fraction(score['b_mk']) / 1000):.6f} K; winner {score['winner'].upper()}")
    print("Saved bytes and offline arithmetic verified." if not args.tool else
          "Saved bytes, offline arithmetic and direct native replay verified.")


if __name__ == "__main__":
    main()
