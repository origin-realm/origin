[ORIGIN Fieldbook](index.md) / Computation · 11 of 12

# When does the counter change?

Can a brief check miss a counter-rule change? Yes. Under the default edit, plain and changed totals match at steps 0 and 1 (0, 2), then first differ at step 2: 4 versus 5. If the rate instead rises every third step, both traces remain equal through step 2, so a check that stops there misses the change. These figures are arithmetic predictions, not measurements, a native run, or a saved-history receipt.

![Predicted totals for unchanged and changed counter rules; the default traces first separate at step 2, at 4 versus 5 points.](art/pulse-plate.svg)

| Step | Plain total | Default edited total | First difference? |
|---:|---:|---:|---|
| 0 | 0 | 0 | No |
| 1 | 2 | 2 | No |
| 2 | 4 | 5 | Yes |
| 3 | 6 | 8 | No new first difference |

To test the prediction natively, use a trusted `origin-world` executable and Go 1.23 or later. Follow the guide to create fresh `plain` and `pulse` author directories, leaving the plain source unchanged. In `pulse/world.go`, replace `s.Total += s.Rate` in `advance` with:

```go
if step%2 == 0 && s.Rate < 9 {
    s.Rate++
}
s.Total += s.Rate
```

Run both histories through step 3, then make separate `show` reads. Require `verified: true`, head 3, totals 6 and 8, and rates 2 and 3. `compare-authors` should identify the first total difference at step 2 (plain 4, pulse 5); keep each side’s source and history digests. The histories are native evidence of those local rule executions, not measurements of an external process.

For a negative control, remove the added rate block from the pulse source and replay it. A replay refusal is expected; a compile error is not the check. Restore the block and verify the same head, total, and digest. See [Build a local Go world](../guide/rules/build-a-go-world.md#start-with-two-author-directories), including [separate replay checks](../guide/rules/build-a-go-world.md#run-both-rules-and-replay-their-histories) and [the wrong-source control](../guide/rules/build-a-go-world.md#refuse-the-wrong-source-then-restore-the-match).

---

[← Has the machine stopped, or have you?](counter.md) · [One last bit →](rounding.md)

[Open the offline edition](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-site.zip) · [All results](index.md)
