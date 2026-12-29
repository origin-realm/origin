"""Build and replay bounded, externally pinned nearest-binary64 layers."""

import argparse
from hashlib import sha256
from importlib import import_module
from io import BytesIO
import json
import os
from pathlib import Path
import re
import subprocess
import sys

import deep_midpoints
import log1p_midpoints
import provided_reference


VERSION = "nearest-reference-layers-v1"
OPS = ("acos", "asin", "atan2", "cbrt", "cos", "exp", "expm1", "fma", "hypot",
       "log", "log10", "log1p", "muladd", "pow", "sin", "sincos", "sqrt", "tanh")
INPUT_COUNTS = dict.fromkeys(OPS, 1)
INPUT_COUNTS.update(atan2=2, fma=3, hypot=2, muladd=3, pow=2)
OUTPUT_COUNTS = dict.fromkeys(OPS, 1)
OUTPUT_COUNTS["sincos"] = 2
DEEP = tuple(op for op in OPS if op in deep_midpoints.OPERATIONS or op == "log1p")
MAX_SLOTS = 128
MAX_PAYLOAD = MAX_SLOTS * len(OPS) * 128 + 256
WORD = re.compile(rb"[0-9a-f]{16}")
DIGEST = re.compile(r"[0-9a-fA-F]{64}")
TERMINAL_ESCAPE = re.compile(r"\x1b\[[0-?]*[ -/]*[@-~]")
SIGN, INF, ONE = 1 << 63, 0x7FF0000000000000, 0x3FF0000000000000
TWO, ONE_HALF = 0x4000000000000000, 0x3FF8000000000000
NORMAL, MAX = 1 << 52, INF - 1
NAN, PI2, HUGE = INF | (1 << 51), 0x3FF921FB54442D18, 0x7E37E43C8800759C

COMMON = (0, SIGN, 1, SIGN | 1, NORMAL - 1, SIGN | (NORMAL - 1), NORMAL,
          SIGN | NORMAL, NORMAL + 1, SIGN | (NORMAL + 1), ONE - 1, ONE, ONE + 1,
          SIGN | (ONE - 1), SIGN | ONE, SIGN | (ONE + 1), MAX, SIGN | MAX, INF,
          SIGN | INF, NAN, INF | 1)


def neighbors(word):
    return (word - 1, word, word + 1)


TRIG_EDGES = tuple((word,) for center in (PI2, HUGE) for word in neighbors(center))
FMA_EDGES = ((0x7FE0000000000001, ONE_HALF, SIGN | 1), (MAX, ONE + 1, SIGN | MAX),
             (NORMAL, 0x3CA0000000000000, 1), (ONE, ONE, SIGN | ONE),
             (SIGN, ONE, SIGN), (0, INF, ONE), (MAX, TWO, SIGN | MAX),
             (ONE + 1, ONE_HALF, SIGN | 1))
EDGES = {
    "atan2": ((3, TWO), (SIGN, SIGN), (0, SIGN), (SIGN, 0), (ONE, SIGN | ONE),
              (SIGN | ONE, SIGN | ONE), (SIGN | ONE, TWO), (INF, INF)),
    "hypot": ((3, 4), (INF, NAN), (NAN, SIGN | INF), (MAX, MAX), (NORMAL, 1)),
    "fma": FMA_EDGES,
    "muladd": FMA_EDGES,
    "pow": tuple((TWO, word) for word in neighbors(0xC090CC0000000000)) +
           ((SIGN | TWO, ONE - 1), (SIGN | TWO, TWO), (NAN, 0), (ONE, NAN), (MAX, TWO)),
    "exp": tuple((word,) for center in (0xC0874910D52D3052, 0x40862E42FEFA39EF)
                 for word in neighbors(center)),
    "tanh": tuple((word,) for center in (0x40330FC1931F09CA, 0xC0330FC1931F09CA)
                  for word in neighbors(center)),
    "sin": TRIG_EDGES,
    "cos": TRIG_EDGES,
    "sincos": TRIG_EDGES,
}
LAYER_LIMITS = {"edges": len(COMMON) + 8, "wide": 8 * 2046, "near": 100_000,
                "deep": 100_000, "reduce": 512}


def selection(layer, start, count, op):
    if layer not in LAYER_LIMITS:
        raise ValueError(f"unknown layer {layer!r}")
    if (type(start) is not int or type(count) is not int or start < 0 or
            not 1 <= count <= MAX_SLOTS or start + count > LAYER_LIMITS[layer]):
        raise ValueError(f"request 1..{MAX_SLOTS} slots inside {layer} [0, {LAYER_LIMITS[layer]})")
    available = {"deep": DEEP, "reduce": ("sincos",)}.get(layer, OPS)
    if op is None:
        return available
    if op not in available:
        raise ValueError(f"{op} is not available in layer {layer}")
    return (op,)


def edge_inputs(op, slot):
    arity = INPUT_COUNTS[op]
    special = EDGES.get(op, ())
    if slot < len(special):
        return special[slot]
    if slot < len(special) + len(COMMON):
        word = COMMON[slot - len(special)]
    else:
        word = ONE + (slot - len(special) - len(COMMON) + 2)
    return (word, ONE, 0)[:arity]


def wide_inputs(op, slot):
    arity = INPUT_COUNTS[op]
    # Visit complementary exponent pairs, starting with both extremes.
    # 632 is coprime to 1023, so each cycle covers all normal exponents.
    field_low = 1 + 632 * (slot // 2) % 1023
    exponent = field_low if slot & 1 else 2047 - field_low
    cycle, position = divmod(slot, 2046)
    adjacent = op in ("sin", "cos", "sincos") and exponent >= 1791
    address = position if adjacent else slot
    seed = sha256(f"{VERSION}:wide:{op}:{address}".encode("ascii")).digest()
    words = []
    for index in range(arity):
        raw = int.from_bytes(seed[8 * index:8 * (index + 1)], "big")
        field = exponent if index % 2 == 0 else 2047 - exponent
        if op in ("acos", "asin"):
            field = 1 + (field - 1) % 1022
        sign = raw & SIGN
        if op in ("log", "log10", "sqrt") or (op == "pow" and index == 0):
            sign = 0
        if op == "log1p" and field >= 1023:
            sign = 0
        fraction = raw & (NORMAL - 1)
        if adjacent:
            fraction += cycle if fraction < NORMAL - 7 else -cycle
        words.append(sign | (field << 52) | fraction)
    return tuple(words)


def near_inputs(op, slot):
    oracle = provided_reference.require_oracle()
    index = int(op == "sincos")
    candidates = []
    for inputs in oracle._near_midpoint(op, slot):
        lower, upper = oracle._midpoint_distance(oracle._steps(op, inputs)[index])
        candidates.append((upper, lower, inputs))
    return min(candidates)[2]


def deep_words(op, slot):
    if op == "log1p":
        return log1p_midpoints.words(slot)
    return deep_midpoints.words(op, slot)


INPUTS = {"edges": edge_inputs, "wide": wide_inputs, "near": near_inputs}


def reduce_words():
    try:
        return import_module("sincos_reduction").words
    except ModuleNotFoundError as error:
        if error.name != "sincos_reduction":
            raise
        raise ValueError("reduce requires the optional sincos_reduction module") from error


def encode_row(op, words):
    return (op + " " + " ".join(f"{word:016x}" for word in words) + "\n").encode("ascii")


def digest(data):
    return sha256(data).hexdigest()


def receipt_bytes(layer, start, count, op, ops, inputs, answers):
    values = {
        "version": VERSION, "layer": layer, "start": start, "stop": start + count,
        "op": op, "rows": count * len(ops),
        "outputs": count * sum(OUTPUT_COUNTS[name] for name in ops),
        "inputs_sha256": digest(inputs), "answers_sha256": digest(answers),
    }
    return (json.dumps(values, sort_keys=True, separators=(",", ":")) + "\n").encode("ascii")


def make_block(layer, start, count, op):
    ops = selection(layer, start, count, op)
    oracle = provided_reference.require_oracle()
    oracle_shape = {name: (arity, 1 if name == "muladd" else len(functions))
                    for name, (arity, functions) in oracle.OPERATIONS.items()}
    if oracle_shape != {name: (INPUT_COUNTS[name], OUTPUT_COUNTS[name]) for name in OPS}:
        raise ValueError("oracle operations do not match the v1 input and result layout")
    rows, independent = [], []
    reduction = reduce_words() if layer == "reduce" else None
    for slot in range(start, start + count):
        for name in ops:
            try:
                if reduction is not None:
                    words = reduction(slot)
                elif layer == "deep":
                    words = deep_words(name, slot)
                else:
                    words = INPUTS[layer](name, slot)
                arity = INPUT_COUNTS[name]
                rows.append(encode_row(name, words[:arity]))
                if reduction is not None or layer == "deep":
                    independent.append(encode_row(name, words))
            except (ValueError, ArithmeticError) as error:
                raise ValueError(f"{layer}:{slot}:{name}: {error}") from error
    inputs = b"".join(rows)
    stream = BytesIO()
    try:
        certified = provided_reference.write_answers(BytesIO(inputs), stream)
    except (ValueError, ArithmeticError) as error:
        line = re.match(r"line ([0-9]+):", str(error))
        if not line or not 1 <= int(line[1]) <= len(rows):
            raise
        offset = int(line[1]) - 1
        slot, position = divmod(offset, len(ops))
        raise ValueError(f"{layer}:{start + slot}:{ops[position]}: {error}") from error
    if certified != len(rows):
        raise ValueError(f"certified {certified} rows, expected {len(rows)}")
    answers = stream.getvalue()
    check_stream(ops, count, inputs, answers)
    for offset, (certified_row, expected) in enumerate(
            zip(answers.splitlines(keepends=True)[1:-1], independent)):
        if certified_row != expected:
            slot, position = divmod(offset, len(ops))
            raise ValueError(f"{layer}:{start + slot}:{ops[position]}: independent answer disagreement: "
                             f"{certified_row.strip().decode('ascii')} vs {expected.strip().decode('ascii')}")
    return inputs, answers, receipt_bytes(layer, start, count, op, ops, inputs, answers)


def require_pin(receipt, expected):
    if not DIGEST.fullmatch(expected):
        raise ValueError("expected a 64-digit SHA-256 receipt pin")
    actual = digest(receipt)
    if actual != expected.lower():
        raise ValueError(f"receipt SHA-256 mismatch: got {actual}, expected {expected.lower()}")


def save(destination, block):
    # Final receipt is the completion marker. No existing path is overwritten.
    destination.mkdir()
    for name, content in zip(("inputs.txt", "answers.txt", "receipt.json"), block):
        with (destination / name).open("xb") as file:
            file.write(content)


def read_limited(path, limit):
    with path.open("rb") as file:
        data = file.read(limit + 1)
    if len(data) > limit:
        raise ValueError(f"{path.name} exceeds the block size limit")
    return data


def check_stream(ops, count, inputs, answers):
    source = inputs.splitlines(keepends=True)
    result = answers.splitlines(keepends=True)
    rows = count * len(ops)
    if (len(source) != rows or len(result) != rows + 2 or
            result[0] != provided_reference.HEADER or result[-1] != f"end {rows}\n".encode("ascii")):
        raise ValueError("stream length, header, or completion row does not match the receipt")
    for index, (provided, checked) in enumerate(zip(source, result[1:-1]), 1):
        op = ops[(index - 1) % len(ops)]
        arity = INPUT_COUNTS[op]
        expected_outputs = OUTPUT_COUNTS[op]
        fields = checked[:-1].split(b" ")
        if (not checked.endswith(b"\n") or fields[0] != op.encode("ascii") or
                len(fields) != 1 + arity + expected_outputs or
                not all(WORD.fullmatch(word) for word in fields[1:]) or
                provided != b" ".join(fields[:arity + 1]) + b"\n"):
            raise ValueError(f"input or answer row {index} does not match the receipt layout")


def verify(directory, expected):
    receipt = read_limited(directory / "receipt.json", 2048)
    require_pin(receipt, expected)
    values = json.loads(receipt)
    if not isinstance(values, dict) or values.get("version") != VERSION:
        raise ValueError("unsupported receipt version")
    layer, start, stop, op = (values.get(key) for key in ("layer", "start", "stop", "op"))
    if not isinstance(layer, str) or type(start) is not int or type(stop) is not int:
        raise ValueError("invalid receipt address")
    count = stop - start
    ops = selection(layer, start, count, op)
    inputs = read_limited(directory / "inputs.txt", MAX_PAYLOAD)
    answers = read_limited(directory / "answers.txt", MAX_PAYLOAD)
    if receipt != receipt_bytes(layer, start, count, op, ops, inputs, answers):
        raise ValueError("payload SHA-256 or receipt fields do not match")
    check_stream(ops, count, inputs, answers)
    return values, ops, inputs, answers


def replay(directory, destination, expected, line):
    values, ops, inputs, answers = verify(directory, expected)
    if not 2 <= line <= values["rows"] + 1:
        raise ValueError("line must name a data row, excluding header and footer")
    slot, offset = divmod(line - 2, len(ops))
    absolute_slot = values["start"] + slot
    op = ops[offset]
    rebuilt = make_block(values["layer"], absolute_slot, 1, op)
    original = inputs.splitlines(keepends=True)[line - 2], answers.splitlines(keepends=True)[line - 1]
    if rebuilt[0] != original[0] or rebuilt[1].splitlines(keepends=True)[1] != original[1]:
        raise ValueError(f"replay differs at {values['layer']}:{absolute_slot}:{op}")
    save(destination, rebuilt)
    return (values["layer"], absolute_slot, op), rebuilt


def print_block(block):
    receipt = json.loads(block[2])
    print(f"Rows: {receipt['rows']}; result words: {receipt['outputs']}; next slot: {receipt['stop']}.")
    print(f"Receipt SHA-256: {digest(block[2])}")


def check_go(root, answers, receipt):
    """Run only the provided-reference target and require its real count."""
    env = dict(os.environ, NEAREST_PROVIDED_ANSWERS=str(answers.resolve()),
               GOMAXPROCS="1", GOENV="off", GOFLAGS="", GOTOOLCHAIN="local",
               GOPROXY="off", GOSUMDB="off")
    command = ("go", "test", "-p=1", "-count=1", "-v", "-run",
               "^TestProvidedReference$", "./seshat/nearest")
    try:
        result = subprocess.run(command, cwd=root, env=env, timeout=45,
                                capture_output=True, text=True, encoding="utf-8", errors="replace")
    except subprocess.TimeoutExpired as error:
        for stream in (error.stdout, error.stderr):
            if stream:
                if isinstance(stream, bytes):
                    stream = stream.decode("utf-8", errors="replace")
                print(stream, end="")
        raise ValueError("Go check exceeded its 45-second timeout") from error
    print(result.stdout, end="")
    print(result.stderr, end="", file=sys.stderr)
    if result.returncode:
        raise ValueError(f"Go check exited {result.returncode}; use the reported answer-file line to replay")
    log = TERMINAL_ESCAPE.sub("", result.stdout + "\n" + result.stderr)
    ran = re.search(r"^=== RUN[ \t]+TestProvidedReference[ \t]*$", log, re.MULTILINE)
    passed = re.search(r"^[ \t]*--- PASS: TestProvidedReference(?: \([^\n]*\))?[ \t]*$",
                       log, re.MULTILINE)
    skipped = re.search(r"^[ \t]*--- SKIP: TestProvidedReference\b", log, re.MULTILINE)
    counts = re.findall(r"\bchecked ([0-9]+) provided rows and ([0-9]+) result words\b", log)
    expected = [(str(receipt["rows"]), str(receipt["outputs"]))]
    if not ran or not passed or skipped or counts != expected:
        raise ValueError("Go log must show RUN, PASS, no skip, and the exact receipt row/result counts")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    build = commands.add_parser("build", help="write a fresh bounded block")
    build.add_argument("layer", choices=LAYER_LIMITS)
    build.add_argument("destination", type=Path)
    build.add_argument("--start", type=int, default=0)
    build.add_argument("--count", type=int, default=1)
    build.add_argument("--op", choices=OPS)
    build.add_argument("--expect", help="externally recorded receipt SHA-256")
    check = commands.add_parser("verify", help="check a saved block against an external pin")
    check.add_argument("--go", type=Path, metavar="ROOT", help="also run the Go test from ROOT")
    repeat = commands.add_parser("replay", help="regenerate a pinned block's reported Go line")
    for command in (check, repeat):
        command.add_argument("directory", type=Path)
        command.add_argument("--expect", required=True, help="externally recorded receipt SHA-256")
    repeat.add_argument("destination", type=Path)
    repeat.add_argument("--line", required=True, type=int)
    args = parser.parse_args()
    try:
        if args.command == "build":
            block = make_block(args.layer, args.start, args.count, args.op)
            if args.expect is not None:
                require_pin(block[2], args.expect)
            save(args.destination, block)
            print_block(block)
        elif args.command == "verify":
            values, _, _, _ = verify(args.directory, args.expect)
            print(f"Verified {values['rows']} rows and {values['outputs']} result words.")
            if args.go is not None:
                check_go(args.go.resolve(), args.directory / "answers.txt", values)
        else:
            address, block = replay(args.directory, args.destination, args.expect, args.line)
            print(f"Replayed {address[0]}:{address[1]}:{address[2]}:")
            print(block[1].splitlines()[1].decode("ascii"))
            print_block(block)
    except (ValueError, ArithmeticError, OSError) as error:
        parser.exit(1, f"{error}\n")


if __name__ == "__main__":
    main()

