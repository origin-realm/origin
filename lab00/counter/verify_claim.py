"""Check a certificate against an independently assigned counter machine."""
import argparse
import json
from pathlib import Path
import re
import subprocess
import sys


# checker.py reads at most the format limit plus one byte to detect oversize input.
PROOF_LIMIT = 1 << 20
JSON_SPACE = re.compile(r"[ \t\r\n]*")


def unique_object(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("duplicate JSON key")
        result[key] = value
    return result


def invalid_constant(value):
    raise ValueError(f"invalid JSON value: {value}")


DECODER = json.JSONDecoder(
    object_pairs_hook=unique_object, parse_constant=invalid_constant
)


def assigned_machine(args):
    if args.request:
        request = DECODER.decode(args.request.read_text(encoding="utf-8"))
        if not isinstance(request, dict) or not isinstance(request.get("lines"), list):
            raise ValueError("--request needs an original prover request with machine and lines")
        if not all(isinstance(line, str) for line in request["lines"]):
            raise ValueError("--request lines must be strings")
        machine = request.get("machine")
    else:
        machine = args.machine_file.read_text(encoding="utf-8")
        if machine.endswith("\n"):
            machine = machine[:-1]
    if not isinstance(machine, str) or not machine or "\n" in machine or "\r" in machine:
        raise ValueError("the assigned machine must be one nonempty line")
    return machine


def reply_certificate(text):
    reply = DECODER.decode(text)
    if not isinstance(reply, dict) or type(reply.get("ok")) is not bool or "certificate" not in reply:
        raise ValueError("--reply needs a prove.py reply with ok and certificate")
    if reply["ok"] is False or reply["certificate"] is None:
        return None
    if not isinstance(reply["certificate"], dict):
        raise ValueError("the producer's certificate must be an object or null")

    # Walk the validated top-level object to copy the value, not reserialize it.
    at = JSON_SPACE.match(text).end() + 1
    for key in reply:
        _, key_end = DECODER.raw_decode(text, JSON_SPACE.match(text, at).end())
        colon = JSON_SPACE.match(text, key_end).end()
        start = JSON_SPACE.match(text, colon + 1).end()
        _, end = DECODER.raw_decode(text, start)
        if key == "certificate":
            return text[start:end].encode("utf-8")
        at = JSON_SPACE.match(text, end).end() + 1


def report(code, status, **details):
    print(json.dumps({"status": status, **details}))
    return code


def verify(args, machine, proof):
    checker = Path(__file__).with_name("checker.py")
    try:
        checked = subprocess.run(
            [sys.executable, "-B", str(checker)],
            input=proof,
            capture_output=True,
            timeout=10,
        )
    except subprocess.TimeoutExpired:
        return report(3, "unfinished", reason="checker subprocess timed out")
    except OSError as error:
        return report(4, "execution-error", reason=str(error))
    if checked.returncode == 3 and not checked.stdout.strip():
        return report(3, "unfinished", reason=checked.stderr.decode("utf-8", "replace").strip())
    if checked.returncode != 0:
        return report(4, "execution-error", checker_exit=checked.returncode,
                      reason=checked.stderr.decode("utf-8", "replace").strip())

    try:
        answer = DECODER.decode(checked.stdout.decode("utf-8"))
    except (ValueError, RecursionError):
        return report(4, "execution-error", reason="checker returned invalid JSON")
    if not isinstance(answer, dict) or type(answer.get("accepted")) is not bool:
        return report(4, "execution-error", reason="checker did not return an acceptance decision")

    certificate = None
    if len(proof) <= PROOF_LIMIT:
        try:
            certificate = DECODER.decode(proof.decode("utf-8"))
        except (ValueError, RecursionError):
            pass
    if answer["accepted"] is False:
        if (isinstance(certificate, dict) and certificate.get("verdict") == "unknown"
                and certificate.keys() <= {"verdict", "prefix_stop"}):
            return report(6, "no-certificate", reason="search returned unknown",
                          prefix_stop=certificate.get("prefix_stop"))
        return report(1, "rejected", checker=answer)

    if not isinstance(certificate, dict):
        return report(4, "execution-error", reason="cannot bind the checker's result to the certificate")
    verdict = answer.get("verdict")
    if verdict not in ("halts", "nonhalts", "rule"):
        return report(4, "execution-error", reason="checker did not return a recognized verdict")
    if certificate.get("machine") != machine:
        return report(5, "claim-mismatch", reason="certificate machine differs from assignment",
                      checker=answer)
    if verdict != args.expect:
        return report(5, "claim-mismatch", expected=args.expect, checker=answer)
    if args.save_proof:
        try:
            with args.save_proof.open("xb") as output:
                output.write(proof)
        except OSError as error:
            return report(4, "execution-error", reason=f"cannot save extracted certificate: {error}")
    return report(0, "verified", checker=answer)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    assignment = parser.add_mutually_exclusive_group(required=True)
    assignment.add_argument("--request", type=Path, help="original prove.py request (machine and lines)")
    assignment.add_argument("--machine-file", type=Path, help="externally assigned machine, one UTF-8 line")
    parser.add_argument("--expect", choices=("halts", "nonhalts"), required=True)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--proof", type=Path, help="received certificate JSON")
    source.add_argument("--reply", type=Path, help="existing prove.py reply")
    parser.add_argument("--save-proof", type=Path, help="save the verified certificate from --reply to a new file")
    args = parser.parse_args()
    if args.save_proof and not args.reply:
        parser.error("--save-proof requires --reply")
    try:
        machine = assigned_machine(args)
        if args.proof:
            with args.proof.open("rb") as source_file:
                proof = source_file.read(PROOF_LIMIT + 1)
        else:
            proof = reply_certificate(args.reply.read_bytes().decode("utf-8"))
            if proof is None:
                return report(6, "no-certificate", reason="producer returned no successful certificate")
    except (OSError, ValueError, RecursionError) as error:
        return report(2, "input-error", reason=str(error))
    return verify(args, machine, proof)


if __name__ == "__main__":
    sys.exit(main())
