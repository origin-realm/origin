# Carry an acknowledged ManagedRun cut

Use this for a single, stand-alone native `kernel.ManagedRun` with a world
journal and a moment journal. It checks that the destination holds the same
closed cut as the source, then lets an unsealed run continue through its
ordinary `ManagedRun` entry points. It does not move files.

## At the source

1. Stop submitting and settle the last desired moment through the native API.
   Close the writer and check its close error. Keep the source pair quiescent
   through capture and copying. A genesis-only pair, frozen work, and a
   started attempt without its ACK are not carry cuts.
2. Call `kernel.CaptureManagedRunAnchor(sourceConfig)` with the same
   `ManagedRunConfig` used to create or open the run. If it fails, keep both
   files and diagnose using the native API; do not treat the pair as a carry
   cut.
3. Serialize the returned `kernel.ManagedRunAnchor` with `json.Marshal` and
   retain it independently of the files. The anchor is comparable with Go
   `==` and has a format version. The head's position, payload digest, and
   prefix root identify the complete physical world journal. The other
   digest covers the complete physical moment stream, not just the last ACK.
   The latest ACK ID can be used for native receipt lookup.

## At the destination

Put the two untouched files in a new, isolated directory. Supply the same
version of the realm and the correct native bindings from the caller's
installation, with the original run and resident IDs and the two local paths
in `kernel.ManagedRunConfig`. The anchor does not install or validate the
host's choice of binding code. Keep the installed files out of reach of
uncoordinated writers or replacements.

Use `json.Unmarshal` to load the original anchor from the independent
channel. Do not use an anchor generated from the arriving files or from a
manifest whose only provenance is those files.

- For inspection only, call `kernel.VerifyManagedRunAt(destinationConfig,
  sourceAnchor)`. A sealed cut is verifiable.
- To resume, call `kernel.OpenManagedRunAt(destinationConfig, sourceAnchor)`.
  This performs its own verification under the same native write ownership it
  keeps on success. A prior inspection is optional, not permission to open.
  On success, use `NextMoment`, `Freeze`, `Drive`, and `Settle` as usual and
  check the result of `Close`. Use `VerifiedMomentCut` for historical ACKs.
- On any error, no writer was handed to the caller. An
  `ErrManagedRunAnchorMismatch` means the version is unsupported or the closed
  pair differs from the retained anchor; find the right original evidence
  and, if necessary, re-stage an intact pair without changing either journal.
  `ErrRunSealed` means the anchored cut is verify-only. A native ownership,
  replay, missing-file, incomplete-cut, or durability error is not a match;
  do not fall back to an unchecked open as part of the carry procedure.

After advancing, the destination has a new head. Capture a new anchor after
closing if you intend to carry that new cut. The former anchor does not
verify the new pair as a whole, even though native history retains its cut.

### Advance one moment in a host

The caller supplies the installed destination config, the independently stored
anchor JSON, and a function that prepares prayers for the native next moment.
This example accepts no pre-carving refusals. Replace that check only if the
host explicitly accepts particular refusals; keep the callback read-only.

```go
package yourhost

import (
	"encoding/json"
	"errors"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

func AdvanceCarriedRun(
	config kernel.ManagedRunConfig,
	retainedJSON []byte,
	prayersAt func(spec.WorldMoment) ([]spec.Prayer, error),
) (ack kernel.ManagedMomentCut, err error) {
	var anchor kernel.ManagedRunAnchor
	if err := json.Unmarshal(retainedJSON, &anchor); err != nil {
		return ack, err
	}
	run, err := kernel.OpenManagedRunAt(config, anchor)
	if err != nil {
		return ack, err
	}
	defer func() {
		if closeErr := run.Close(); closeErr != nil {
			ack = kernel.ManagedMomentCut{}
			err = errors.Join(err, closeErr)
		}
	}()

	moment, err := run.NextMoment()
	if err != nil {
		return ack, err
	}
	prayers, err := prayersAt(moment)
	if err != nil {
		return ack, err
	}
	frozen, err := run.FreezeChecked(moment, prayers, func(refused []kernel.MomentRefusal) error {
		if len(refused) != 0 {
			return errors.New("carry: host has not accepted refused inputs")
		}
		return nil
	})
	if err != nil {
		return ack, err
	}
	if _, err := run.Drive(frozen.ID); err != nil {
		return ack, err
	}
	return run.Settle(frozen.ID)
}
```

The host should require a non-nil prayer builder. On failure, this code does
not retry: after native work starts, journals may already hold evidence of an
attempt or an ACK. Inspect that evidence before deciding what to do next.

## Scope

This checks exact bytes against independently trusted source evidence and
uses the existing native replay and durability checks. It is not a transport,
signature, authorization, consent, policy proof, or protection against
continued writes elsewhere or forks. It does not replace the controlled host,
its own binder, a multi-journal installation's handoff, or a static export.
It never appends, truncates, replaces, or repairs either book while checking.
As with native inspection, the files must support the native ownership and
sync operations, including existing-file write access for moment sync where
the platform requires it.
