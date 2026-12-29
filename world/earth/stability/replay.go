package stability

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
)

// Sequence is the native transcript selected for the read-only replay. The
// caller must later supply the actual successful Verify return to Seal.
type Sequence = native.History

// Replay accumulates diagnostics privately while semantic replay is in
// progress. Even a perfectly matching expected transcript is provisional
// until Seal receives the complete successful native verification result.
// No synthetic anchors, mutable native journal, or new clock are involved.
type Replay struct {
	observer     *Observer
	expected     Sequence
	proof        bytes.Buffer
	defaultProof io.Writer
	sealed       bool
	invalid      error
}

func NewReplay(layout model.Grid, initial []model.V2CellState, forcing func(int, int) model.Forcing, config Config, expected Sequence) (*Replay, error) {
	if err := validateSequence(expected); err != nil {
		return nil, err
	}
	if config.RunID != string(expected.RunID) || config.WorldHash != string(expected.WorldHash) || config.InitialAnchor != expected.Cuts[0] {
		return nil, errors.New("stability replay: configured identity or genesis cut differs from the selected native transcript")
	}
	if expected.Initial.StateSHA256 != digestV2States(initial) {
		return nil, errors.New("stability replay: initial fields differ from the selected native genesis receipt")
	}
	replay := &Replay{expected: copySequence(expected), defaultProof: config.Proof}
	// Never write the caller's public evidence destination during replay.
	config.Proof = &replay.proof
	observer, err := NewV2(layout, initial, forcing, config)
	if err != nil {
		return nil, err
	}
	replay.observer = observer
	return replay, nil
}

// ObserveV2 consumes the production before/after fields and real DayResult
// from one semantic Step. Its expected receipt and cut came from the native
// Sequence; a missing callback anchor can be bound to that real selected cut,
// but a conflicting nonzero anchor is never replaced.
func (r *Replay) ObserveV2(input V2Day) error {
	if r.sealed {
		return errors.New("stability replay: a sealed snapshot cannot consume another day")
	}
	if r.invalid != nil {
		return r.invalid
	}
	day := input.Evidence.Receipt.Day
	if day < 1 || day > len(r.expected.Days) {
		return r.reject(fmt.Errorf("stability replay: day %d is outside the selected committed transcript", day))
	}
	if !sameReceipt(input.Evidence.Receipt, r.expected.Days[day-1]) {
		return r.reject(fmt.Errorf("stability replay: day %d differs from its full native receipt", day))
	}
	if input.Evidence.RunID == "" {
		input.Evidence.RunID = string(r.expected.RunID)
	}
	if input.Evidence.RunID != string(r.expected.RunID) {
		return r.reject(errors.New("stability replay: physical fields name another run"))
	}
	want := r.expected.Cuts[day]
	if input.Evidence.Anchor.Position == 0 {
		input.Evidence.Anchor = want
	} else if input.Evidence.Anchor != want {
		return r.reject(fmt.Errorf("stability replay: day %d names another native cut", day))
	}
	if err := r.observer.ObserveV2(input); err != nil {
		return r.reject(err)
	}
	return nil
}

// Seal must be called only with the successful complete native Verify result
// from this exact replay. It compares the entire initial receipt, each daily
// receipt, every cut, the archive head and all native identity fields.
func (r *Replay) Seal(verified Sequence) error {
	if r.sealed {
		if sameSequence(r.expected, verified) {
			return nil
		}
		return errors.New("stability replay: a sealed snapshot cannot be rebound to another transcript")
	}
	if r.invalid != nil {
		return r.invalid
	}
	if err := validateSequence(verified); err != nil {
		return r.reject(err)
	}
	if !sameSequence(r.expected, verified) || r.observer.lastDay != len(verified.Days) {
		return r.reject(errors.New("stability replay: successful native verification does not prove the complete observed transcript"))
	}
	r.sealed = true
	return nil
}

// Result is unavailable before Seal and after any rejected observation.
// Its diagnostic status can still be failed or incomplete: native correctness
// does not imply climatic stability or the availability of pure-ice evidence.
func (r *Replay) Result() (Report, Climatology, error) {
	if err := r.ready(); err != nil {
		return Report{}, Climatology{}, err
	}
	return r.observer.Report(), r.observer.Climatology(), nil
}

// WriteProof exposes only the private proof of a fully sealed replay. A nil
// destination selects the original Config.Proof writer. Filesystem atomic
// publication remains the caller's responsibility after this method succeeds.
func (r *Replay) WriteProof(destination io.Writer) error {
	if err := r.ready(); err != nil {
		return err
	}
	if destination == nil {
		destination = r.defaultProof
	}
	if destination == nil {
		return errors.New("stability replay: no diagnostic proof destination")
	}
	_, err := io.Copy(destination, bytes.NewReader(r.proof.Bytes()))
	return err
}

func (r *Replay) ready() error {
	if r.invalid != nil {
		return r.invalid
	}
	if !r.sealed {
		return errors.New("stability replay: native verification has not sealed this diagnostic snapshot")
	}
	return nil
}

func (r *Replay) reject(err error) error {
	r.invalid = err
	return err
}

func validateSequence(sequence Sequence) error {
	if sequence.AionID == "" || sequence.RunID == "" || sequence.WorldHash == "" || sequence.Initial.Day != 0 || len(sequence.Cuts) != len(sequence.Days)+1 || sequence.Cuts[0].Position < 1 {
		return errors.New("stability replay: incomplete native identity, genesis or cut sequence")
	}
	for i, receipt := range sequence.Days {
		if receipt.Day != i+1 || sequence.Cuts[i+1].Position <= sequence.Cuts[i].Position {
			return errors.New("stability replay: native committed days or cuts are not contiguous and ordered")
		}
	}
	if sequence.Head.Position < sequence.Cuts[len(sequence.Cuts)-1].Position {
		return errors.New("stability replay: selected head precedes its last committed day")
	}
	return nil
}

func sameSequence(left, right Sequence) bool {
	if left.AionID != right.AionID || left.RunID != right.RunID || left.WorldHash != right.WorldHash || left.Head != right.Head || !sameReceipt(left.Initial, right.Initial) || len(left.Days) != len(right.Days) || len(left.Cuts) != len(right.Cuts) {
		return false
	}
	for i, receipt := range left.Days {
		if !sameReceipt(receipt, right.Days[i]) {
			return false
		}
	}
	for i, cut := range left.Cuts {
		if cut != right.Cuts[i] {
			return false
		}
	}
	return true
}

func copySequence(sequence Sequence) Sequence {
	copy := sequence
	copy.Days = make([]model.DayReceipt, len(sequence.Days))
	copy.Cuts = append(sequence.Cuts[:0:0], sequence.Cuts...)
	copy.Initial = copyReceipt(sequence.Initial)
	for i, receipt := range sequence.Days {
		copy.Days[i] = copyReceipt(receipt)
	}
	return copy
}

func copyReceipt(receipt model.DayReceipt) model.DayReceipt {
	copy := receipt
	copy.Budget.Process = make(map[string]string, len(receipt.Budget.Process))
	for key, value := range receipt.Budget.Process {
		copy.Budget.Process[key] = value
	}
	return copy
}

func digestV2States(states []model.V2CellState) string {
	physical, ice := make([]model.CellState, len(states)), make([]model.V2IceState, len(states))
	for i, state := range states {
		physical[i], ice[i] = state.Physical, state.Ice
	}
	return v2Digest(physical, ice)
}
