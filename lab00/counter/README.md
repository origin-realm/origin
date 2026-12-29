# Counter machine checker

From the ORIGIN repository root, build `go build -o counter ./lab00/counter/cmd/counter`, or replace `counter` below with `go run ./lab00/counter/cmd/counter`. No network connection or machine roster is needed.

```text
counter look -n 10 -mod 6 0+B_0-BC_1+*
counter search 0+A
counter search -pc A -params 5 -stride 12 -mod 24 -time 10s 0+A
counter search -prefix-steps 5000000 0+B_0+C_0+D_0+E_0-E*
counter check proof.json
counter run -steps 1000000 0+A
```

`look` starts at step 0. `delta` gives the change in each register since the last visit to the same instruction; `remainder` lists residues in order for moduli 2 through `-mod`. `search` emits a complete certificate or, if it finds none, `{"verdict":"unknown"}`. Pipe `counter search 0+A | counter check -` to check the result immediately. `run` defaults to a one-second limit; `stopped:false` does not prove nontermination.

`search` accepts an optional `-prefix-steps N` (a positive decimal integer no greater than `18446744073709551615`). It bounds only the **concrete prefix** from the all-zero start, not subsequent induction or the number of symbolic macro calls. An original instruction counts as one step. Repeating a loop of length L through a macro k times counts as k × L original steps but only one entry action. With N set, the concrete prefix can use up to the 2048 entry actions allowed by the checker. A halt exactly at either limit can still yield a certificate. Without the option, search and output are unchanged.

With N set, a successful search still emits the complete certificate in its usual form. When no certificate is found, the reply also includes `prefix_stop`:

| Value | Meaning |
|---|---|
| `step-budget` | The concrete prefix reached its original-step limit (including a tie with the entry-action limit). |
| `entry-limit` | The concrete prefix reached 2048 entry actions first. |
| `no-certificate` | The concrete prefix encountered a continuing loop, and subsequent induction did not yield a certificate. |
| `timeout` | The concrete prefix ran out of time before reaching the bounds above. |
| `internal-error` | Concrete execution halted, but this tool could not encode a certificate or get it accepted by its checker. |

If the concrete prefix already reached a limit, a later induction timeout does not change the stop reason. `unknown` is neither a halting nor a nontermination verdict. Go's `Search` still returns only the certificate or `nil`; use `SearchWithStatus` for the reason from the same search engine.

There are three accepted verdicts: `halts`, `nonhalts`, and `rule`. The `rule` verdict only says that a rule is valid and reachable from the start; it says nothing about whether the machine halts. The host should check for the intended verdict. The Go entry point is `counter.Check(input []byte) (result []byte, err error)`. On rejection, it returns both a diagnostic JSON reply and non-nil `ErrRejected`, so ledger replay cannot mistake rejection for acceptance. The `check` command writes the diagnostic to stdout as usual. Exceeding 5 seconds or 1 GiB leaves the check unfinished: no stdout, exit code 3, neither acceptance nor rejection. For an independent check, run `python -B lab00/counter/checker.py < proof.json` from the repository root. The host that assigns the problem must also match the certificate's `machine` to the assigned machine.

## Relay verification

`counter relay -` reads a JSON object from stdin: `rule` is the prior contributor's complete, unmodified certificate, and `proof` is the new certificate. The prior certificate must independently pass `counter check -` with the `rule` verdict. Its `entry.target` identifies the macro that can be reused. The new certificate uses the ordinary certificate format, but in `macros` it must replace the reused macro with a `{"prior_rule":true}` slot, leaving all macro indexes unchanged. The `machine` fields must match.

If the prior macro has `groups`, the slot must also include `"families":[...]`: in the prior macro's `groups` order, give the index of each corresponding family in the new certificate's `families` array. The checker compares initial values and recurrences for each family. Omit `families` if there are no groups. Do not also inline the same macro. From the all-zero start, the checker follows the branches actually taken by the new certificate. Only a concrete, non-base-case call to the supplied macro counts as reuse. An unreached call or a call that only ever runs zero turns does not count.

The checker verifies the prior certificate from scratch, then uses its declared and proved macro to check the new certificate. Success still returns `accepted:true` with an ordinary `verdict`. On failure, it returns `accepted:false`; the `rule` or `proof` prefix in `at` identifies which certificate failed (`relay_missing_rule` is returned directly if the rule is missing). This rejects the certificate, not the claim that the machine halts or runs forever. Exit code 0 only means the check finished: verify both `accepted:true` and the intended `verdict`. The combined relay document is limited to 1 MiB. A concrete witness checks at most 4096 items (actions, proof nodes, and candidate family levels). Arguments may have at most 4096 bits, and family levels are checked only through level 256. A missing witness or a witness limit returns `relay_unwitnessed`. Time or memory exhaustion follows `check`: no stdout and exit code 3. In Go, call `counter.CheckRelay(input)`; `counter.Check` still handles only ordinary certificates.

## Rule text and migration

The optional producer `python -B lab00/counter/prove.py` reads JSON on stdin. For example, a family declaration is `let P=0:2P+1`, and a recurring shape is `shape C [P+1,0,P+1]`. Use a space or tab after `let` and `shape`. Ordinary rule bodies, machine strings, JSON fields, and certificate syntax are unchanged.

Rule text from older non-English editions is not accepted as-is. To reuse it, work from an earlier copy: migrate the known rule declarations and submitted shapes into the English syntax and verify them again. Do not rewrite source ledgers or prior receipts. Existing certificate JSON does not need this text migration.

