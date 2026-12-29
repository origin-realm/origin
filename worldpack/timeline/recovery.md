# Interrupted native timeline publication

Use this guide when operating or maintaining a native timeline after a write
stops unexpectedly. Start with the [CLI reference](../../docs/reference/README.md):
use `list` to identify the selected history and `show` to check its saved head.
Let the writer stop, preserve the original timeline and any required parent
histories, and diagnose on a separate copy.

`cut.json` names the committed extent of `history.jsonl`: `position`, `bytes`,
and `prefix_root` describe the retained prefix. `pending: true` does not
advance that boundary. Even complete records past it are uncommitted. A
failed command may already have published an earlier step; do not infer the
saved head from its exit status or retry blindly.

## Go recovery paths

These are interfaces in `github.com/origin-realm/origin/worldpack/timeline`.
The directory argument is the timeline directory, not the parent data root.

- **Verify first.** With the matching rule, `timeline.Verify(dir, rule)` verifies
  normally and rejects extra bytes. For a modern native history with committed
  genesis and a pending ordinary advance, [`(*Session).VerifyRunPrefix(dir)`](recover.go)
  checks the retained history without editing it or admitting the tail. It
  gives the `expectedRoot` for checked resume via
  [`(*Session).RunWithCheckedRecovery(dir, until, expectedRoot, opts)`](ledger.go).
  The writer rechecks the root and pending publication.
- **Recover an interrupted publication.** [`timeline.RecoverInterrupted(dir)`](recover.go)
  does not run the world rule. It can clear an admissible pending publication
  under writer ownership. For a nonempty tail, it durably saves
  `recovery-tail-<fingerprint>.json` before truncating the journal, then clears
  the pending marker. An absent directory or cut can return success without
  recovering anything. Verify with the matching rule before using the result.
- **Restore the archived interruption.** [`timeline.RestoreInterrupted(dir, name)`](recovery_archive.go)
  is a separate operation, also wrapped by the [internal helper](internal/tailrestore/main.go).
  It takes the archive's filename in that timeline directory and puts back
  the exact pre-recovery journal and pending marker, not a new commit. It
  keeps the archive and refuses a changed archive, a mismatched current
  boundary or tail, or later committed steps. The archive does not contain the
  retained prefix and is not a standalone backup. An I/O failure can leave
  the journal changed before the marker is replaced; preserve and inspect both.

Treat a rejection as a reason to preserve the files, not to edit the marker,
journal, archive or lock. Low-level cleanup refuses a damaged committed prefix,
extra bytes without `pending`, a tail exceeding one publication, an uncommitted
fork change, or a partial resident request it cannot classify. Keep pending
forks for the matching world rule. If committed bytes or required
parents are missing or damaged, use and verify an intact copy instead.

An interrupted or missing record is not authority to ask a resident again or
to supply a grant by hand.
