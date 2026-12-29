# Bell Quay: retain a local shift

Import `github.com/origin-realm/origin/worldpack/bellquay`. These APIs use the
same authored rulebook as the in-memory Bell Quay preview. The preview does
not open these saves. Use an absolute save path on a local filesystem;
the public journal's initial publication requires hard links.

## Two successive native writes

This is the **public operator** entry. An operator chooses for a keeper
and sees the public register; the two fictional keepers are not logins.

1. Create a new journal with `bellquay.Prepare(path)`. Ren is signed for
   the low bell and Mira for the high bell. Use `PrepareEmpty` instead
   to begin before either has signed.
2. Read `seen, err := bellquay.Open(path)`. At the signed opening, call
   `bellquay.ActAndObserve(path, seen.Head, "ren-fulfil-low")` to append
   Ren's granted choice at moment 2. Check the returned notice for the verdict.
3. Close the first caller. In a new process, call `Open(path)` on the same
   file, use the new `Head` with `ActAndObserve(path, head, "mira-fulfil-high")`,
   then reopen to verify both fulfilments.

Keep the head with the notice that supplied it, not the last event ID.
Reusing the first head now returns `ErrStaleHead` without submission
(check with `errors.Is`). If the choice was recorded and its exact head
was captured but the matching notice could not be returned,
`ActAndObserve` returns a zero notice and a `*bellquay.CommittedReadbackError`.
`errors.As` finds the error; its `CommittedHead()` returns the captured
head. `errors.Is` and `errors.Unwrap` can still inspect the original cause.

After reopening the operator process, use the retained committed head
to check the result with `Open`. `Open` is read-only. A different head
or a failed read does not show that the choice was lost and is not a
reason to submit it again. Other errors do not in general rule out
submission either.

Here is the same read-only check in the original process (import
`errors` and `github.com/origin-realm/origin/worldpack/bellquay`):

```go
func actAndRead(path string, head bellquay.VisitHead, choice string) (bellquay.Notice, error) {
	notice, err := bellquay.ActAndObserve(path, head, choice)
	var committed *bellquay.CommittedReadbackError
	if errors.As(err, &committed) {
		// Retain committed.CommittedHead() if the result must be checked later.
		current, openErr := bellquay.Open(path)
		if openErr == nil && current.Head == committed.CommittedHead() {
			return current, nil
		}
	}
	return notice, err
}
```

## Hand off a private decision at one deadline

The **Pair** entry uses a separate local save directory and the original
private observation extension to the same rulebook. Start a new directory
with `bellquay.StartPair(ctx, dir, "mira", "ren")`: Mira is invited first,
while Ren holds the bell. Retain the returned opening pin outside the save.

Call `bellquay.ChoosePair(ctx, dir, openingPin, "mira", decide)`. The
`KeeperDecider` receives only Mira's `KeeperFrame`, not the operator report.
If she answers `"pass"`, the call seals a decision and sets `Next` to
`"ren"` without appending to the world journal. Pass the save location and
that report's `Pin` to the next local operator, not to the chooser.

In a fresh process, call `ChoosePair(ctx, dir, passPin, "ren", decide)`.
Ren chooses from his own frame and can answer `"fulfil"`. Retain the new
report's pin and call `bellquay.VerifyPair(ctx, dir, finalPin)` to verify
both decisions and the native effect. If either keeper attempts fulfilment,
a grant **or a denial** spends the deadline and ends the pair. Two passes
end it without a native action. Pair does not support operator cover.

`PendingPairFrame` reads a pending frame for an operator who has already
reserved delivery. It does not deliver, authorize, or prevent redelivery;
the host must retain the original one-shot delivery binding, and `ChoosePair`
still acquires the native reservation and checks the cut again.

Do not reissue an invitation if a reservation, reply, or report is lost.
Keep the original directory and latest separately retained pin; the
verifier refuses incomplete and mismatched evidence. It cannot attest a
player's identity or detect rollback of both the entire save and every
external pin. For only one private chooser, use `StartKeeper`,
`ChooseKeeper`, and `VerifyKeeper`; its explicit `CoverKeeper` path is
separate from Pair.
