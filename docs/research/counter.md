# Counter: verify a certificate for your machine

Starting without a certificate? [Generate and check the manual's Example 2](#generate-and-check-the-manuals-example-2).

## Check a certificate you received

From the root of the source checkout, use Python 3. Give the checker the received certificate and give the wrapper your original assignment separately. A prover request you already have can supply the assignment:

~~~sh
python -B lab00/counter/verify_claim.py --request request.json --expect nonhalts --proof proof.json
~~~

If your assignment is instead a machine string in a UTF-8 text file, use `--machine-file machine.txt` in place of `--request request.json`. The text file contains only the exact machine string, with an optional final newline. A request is the original `prove.py` input with `machine` and `lines`; the wrapper uses the machine, not the rule lines. In either case, choose `--expect halts` or `--expect nonhalts` from the assignment, not from the received proof or producer reply.

The wrapper passes the certificate bytes to the unchanged [Python checker](../../lab00/counter/checker.py). It reports `verified` only if that checker returns `accepted: true`, the verdict equals the independently specified expectation, and the certificate's machine string exactly matches the assignment. This concerns the machine's execution from the standard all-zero start. A `rule` verdict certifies a reachable rule, not halting or nontermination; this wrapper does not bind or verify an independently assigned *specific rule*. For a rule certificate, see the [original checker and relay commands](../../lab00/counter/README.md).

| Exit | Result | Meaning |
| --- | --- | --- |
| 0 | `verified` | The checker accepted the certificate for the assigned machine and expected verdict. |
| 1 | `rejected` | The checker rejected the supplied certificate. This does not establish the opposite verdict. |
| 2 | `input-error` or usage error | The inputs could not be read or did not have the required assignment or reply form. |
| 3 | `unfinished` | Checking did not finish; there is no verdict. |
| 4 | `execution-error` | The checker failed, its output was unusable, or a requested output file could not be saved. |
| 5 | `claim-mismatch` | The checker accepted a certificate, but its machine or verdict was not the one assigned. |
| 6 | `no-certificate` | Search returned `unknown`, or the producer reply contained no successful certificate. This proves neither verdict. |

## If you have a producer reply

If you already have a reply from [`prove.py`](../../lab00/counter/prove.py), you can check the top-level `certificate` and save it in a new file for another reader:

~~~sh
python -B lab00/counter/verify_claim.py --request request.json --expect nonhalts --reply reply.json --save-proof proof.json
~~~

This does not run the producer or search, does not check rule receipts nested in the reply, and does not infer an assignment from the reply. The producer's `ok` flag is not a verdict. On successful verification, `--save-proof` writes the certificate value's original UTF-8 bytes without reserializing it. It does not overwrite an existing file. The original [producer and checker commands](../../lab00/counter/README.md) still work on their original inputs.

## Hand off the result

Keep the original assignment (the exact machine string and its source), the separately stated expected verdict, the original certificate bytes, and the source revision used for checking. If you extracted a certificate, hand off the saved `proof.json` and retain the original reply as provenance. The recipient can run the wrapper with the same independent assignment and then run `counter check proof.json` with the [Go checker](../../lab00/counter/README.md) as a second check. Inspect its JSON, not just the exit status: exit 0 alone does not mean acceptance, and exit 3 with no stdout is unfinished. Require `accepted: true` and the expected verdict; `counter check` alone does not compare the machine with your assignment. If the checkers disagree, retain the inputs and both results rather than reporting a verified claim. There is no need to rerun the producer.

## Generate and check the manual's Example 2

From the root of the source checkout, use Python 3 in a POSIX shell (such as `sh` or `bash`). Create a new directory with `mkdir counter-example-2`; if it already exists, use another unused name in all paths below. Save this as `counter-example-2/request.json` in UTF-8 without a byte-order mark. It contains the exact machine, rules, and shape from [the manual](../../cmd/oh/house/counter-manual.md#example-2).

~~~json
{
  "machine": "0+B_1-HC_0-DB_0-IE_1-*F_1+G_2-FB_2+A_1+C",
  "lines": [
    "let P=0:2P+1",
    "B [a,n,c] -> B [a+n,0,c+n]",
    "C [2n,b,c] -> C [0,b+n,c]",
    "F [0,b,n] -> F [0,b+n,0]",
    "C [P+1,0,c] -> C [1,0,c+P]",
    "shape C [P+1,0,P+1]"
  ]
}
~~~

~~~sh
(set -C; python -B lab00/counter/prove.py < counter-example-2/request.json > counter-example-2/reply.json) &&
python -B lab00/counter/verify_claim.py --request counter-example-2/request.json --expect nonhalts --reply counter-example-2/reply.json --save-proof counter-example-2/proof.json
~~~

The example's claim supplies `--expect nonhalts` before either command runs; the reply does not supply it. Look for exit 0 and `verified`. The producer builds a new certificate from the supplied rules and shape; it does not discover those rules or recover a historical file. The commands do not replace an existing reply or proof.

## What the manual's Example 2 establishes

Example 2 in the [Counter manual](../../cmd/oh/house/counter-manual.md) has nine instructions and starts at `A` with three counters set to zero. A concrete prefix of 11 instructions reaches `C` at `[1,0,1]`. The certificate then uses four proved macros to show a positive-length return to `C` in the family `[P+1,0,P+1]`, with `P` starting at 0 and updating by `P → 2P+1`. The first parameters are 0, 1, 3, and 7. The check establishes the entry and the general return, not just a list of observed visits.

The first visit to `C` is already at step 2, but with `[1,0,0]`. That does not satisfy the family. The entry check must match the actual counters, not just the instruction address. The return is proved only for the layers generated by the recurrence, not for all nonnegative `P`. Start the machine hypothetically at `C [3,0,3]` (`P=2`, outside the family), and it reaches `*` in six instructions: `C → D → I → C → D → E → *`. This is not the execution from `A` with zero counters.

In the original comparison, with a 32-instruction concrete prefix budget, automatic search returned `unknown` with `prefix_stop: "step-budget"`. With the known rules, both checkers accepted the supplied certificate as `nonhalts`. Changing only the claimed entry parameter from `P=0` to `P=1` makes it demand `[2,0,2]` after the same 11 instructions; both checkers rejected that modified certificate at the entry. That rejection says nothing against the original nontermination result. Checking the proof with known rules does not show that search, or anyone without those rules, will discover it.

[Research notes](README.md)
