# Revisit a temporary refusal

`github.com/origin-realm/origin/nous/memory/revisit` lets a caller occasionally
reconsider the same action when its usual policy is **still** suppressing it
because of an earlier temporary refusal. Only the caller can establish that the
action is safe, reversible, and repeatable. Unknown eligibility, a permanent
refusal, or an irreversible action must not be marked `revisit.Retryable`.

Use one `Gate` for an ordered stream of opportunities, not one per action key,
feedback event, or restart. For example, `New(8, 16)` grants on eligible
opportunities 8, 16, and so on through 128, then stops. A zero interval or
limit disables it. Assign positive positions in increasing order from your
existing workflow. Gaps are fine; a repeated or older position neither
advances the cadence nor spends budget. Ineligible positions do not count
toward the cadence.

A periodic cadence can favor one action key or miss a brief opening.
`Consider` does not inspect current conditions or act on feedback. The cap
covers only extra grants, not later normal actions prompted by fresh feedback.

## Recheck a missing local input

Suppose an importer reads a CSV that a separate exporter publishes into a
trusted local directory. The normal importer calls `os.ReadFile`. If that
ordinary open genuinely returned `fs.ErrNotExist`, its negative cache may
suppress the same read on later import opportunities. Pass the original error
only while that entry still suppresses that exact path. If normal policy has
already resumed the read, use the normal path instead.

Limit this to ordinary files in a trusted location where repeating a read is
safe. Do not use it for pipes, devices, or reads with non-repeatable effects.
A permission error, a guessed reason, or a missing acknowledgment is not a
cached file absence. Do not check whether the file exists now to decide
eligibility: discovery is the point of the granted read.

Copy this file into the importer package and use the importer's existing
checkpoint mechanism. `attempted` reports that an actual read was made, even if
that read failed. The caller handles bytes and fresh errors as it normally
would; a new outcome does not give the budget back.

```go
package importer

import (
	"errors"
	"io/fs"
	"os"

	"github.com/origin-realm/origin/nous/memory/revisit"
)

func ReadDeferredInput(
	gate *revisit.Gate,
	position uint64,
	path string,
	cachedReadErr error,
	checkpoint func(revisit.Gate) error,
) (data []byte, attempted bool, err error) {
	var eligibility revisit.Eligibility
	miss, ok := cachedReadErr.(*fs.PathError)
	if ok && miss != nil && miss.Op == "open" && miss.Path == path &&
		errors.Is(miss.Err, fs.ErrNotExist) && !errors.Is(miss.Err, fs.ErrPermission) {
		eligibility = revisit.Retryable
	}

	allowed := gate.Consider(position, eligibility)
	if err := checkpoint(*gate); err != nil {
		return nil, false, err
	}
	if !allowed {
		return nil, false, nil
	}

	data, err = os.ReadFile(path)
	return data, true, err
}
```

For instance, with `revisit.New(2, 1)`, the first eligible scan saves progress
without opening the file. Restore that JSON into a fresh `Gate` on restart.
If the exporter has since placed the CSV and the original miss still suppresses
the ordinary read, the next eligible position checkpoints a spent grant and
then opens the file. Whether the CSV is found or not, total spend remains one.

## Checkpoint and replay

Encode and restore `Gate` directly with `encoding/json`. Use one serialized
owner and retain both cadence and budget by saving progress even on a denied
opportunity. Before performing a granted operation, make the updated snapshot
durable. If saving fails, do not attempt the operation; establish which state
was committed before resuming. On restart, continue the same stream from the
latest trusted snapshot, not from a fresh budget. Do not proceed with live
grants from missing or untrusted state when resuming an existing stream.

A crash after checkpointing can leave a spent grant without an observed
result. Conservatively skip that position or reconcile it with the outside
system; the gate does not give external exactly-once behavior. Valid JSON can
describe an older checkpoint. The gate cannot detect rollback or supply
trust in storage by itself.

Without a live ledger, you can replay the already observed prefix of
`(position, eligibility)` pairs into a scratch gate to see which positions
would have been granted. Do not query present truth, make those attempts, or
replace the live checkpoint with a replay. No new scheduler or log is needed.
