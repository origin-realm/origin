[ORIGIN Fieldbook](index.md) / Computation · 10 of 12

# Did the machine stop?

After four instructions, two counter machines both read `[0, 1]`. One has halted; the other is about to execute `C`. The next instruction, not the register values alone, tells you which happened.

![Two instruction readers show the same values, zero and one. One tape ends at the halt mark; the other points to C.](art/counter-machine.svg)

## Walk both programs

Start at `A` with both registers zero. In `0+B_0-BC_1+*`, underscores separate instructions A, B, and C. A adds one to register 0. B subtracts one and returns to B if that register was positive; at zero, it goes straight to C. C adds one to register 1 and halts. In the second program, change only C’s destination from `*` to `C`.

| Step | Registers in both runs | Original next | Edited next |
| ---: | :--- | :--- | :--- |
| 0 | `[0, 0]` | `A` | `A` |
| 1 | `[1, 0]` | `B` | `B` |
| 2 | `[0, 0]` | `B` | `B` |
| 3 | `[0, 0]` | `C` | `C` |
| 4 | `[0, 1]` | `*` (halt) | `C` |

Work out step five: the original cannot move; the edit reaches `[0, 2]` and still points to C. It is the unconditional jump back to C, not the length of the trace, that shows why the edit keeps going.

## Check the claim, not just the trace

A nine-instruction example visits `C [1, 0, 0]` at step 2 and `C [1, 0, 1]` at step 11. Change the last register of the step-11 claim to zero: the address still matches, but the claimed entry does not. A valid entry alone still proves nothing about later steps.

Bounded search returned `unknown` at its 32-instruction prefix limit. With supplied rules, native checkers accepted `nonhalts`: the certificate shows the entry and a positive-length return from `C [P+1, 0, P+1]` to the next state in that family, starting at `P=0` and updating `P → 2P+1`.

[Reproduce the certificate check with Python](../guide/libraries/bounded-experiments.md#propose-with-python-then-check-in-a-separate-process). Match the machine to your assignment and require `accepted: true` with the intended verdict. Rejection does not establish the opposite.

---

[← How close is close enough?](limits.md) · [When does the counter change? →](pulse.md)

[Open the offline edition](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-site.zip) · [All results](index.md)
