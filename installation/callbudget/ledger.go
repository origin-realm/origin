// Package callbudget adds local provider-call accounting to an existing
// resident supervision operator. It does not authorize or replay world effects.
package callbudget

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
)

const headerName = "budget"

// ErrExhausted means the remaining call count cannot cover a whole phase.
var ErrExhausted = errors.New("call budget: insufficient charges for the next phase")

// Pin is the caller's external reference to a budget. Keep it independently
// of the budget and world directories. Its limit counts provider entries,
// not prices, tokens, remote work, or successful world decisions.
type Pin struct {
	ID        string    `json:"ledger_id"`
	Binding   spec.Hash `json:"operator_binding"`
	Residents int       `json:"residents"`
	Phases    int       `json:"phases"`
	Limit     int       `json:"limit"`
}

// Ledger is a local call budget with an externally retained pin.
type Ledger struct {
	directory string
	pin       Pin
	roster    fixedRoster
}

// The configured roster is only needed to capture the first handoff point.
// It is kept in the enrollment handle, not written to the call ledger.
type fixedRoster [supervision.MaximumPopulationResidents]spec.SelfID

func rosterForConfig(identity supervision.OperatorIdentity, config supervision.Config) (fixedRoster, error) {
	configDigest, err := spec.CanonicalDigest(config)
	if err != nil || identity.ConfigDigest != configDigest || identity.RunID != config.RunID || identity.GenesisSelf != config.GenesisSelf {
		return fixedRoster{}, fmt.Errorf("%w: budget configuration differs from binding", supervision.ErrConflict)
	}
	var roster fixedRoster
	if len(config.Residents) < 2 || len(config.Residents) > len(roster) {
		return roster, fmt.Errorf("%w: invalid number of configured residents", supervision.ErrInvalid)
	}
	for index, member := range config.Residents {
		roster[index] = member.SelfID
	}
	return roster, nil
}

// Ticket names one charged slot in the fixed phase roster. It carries no
// provider input, reply, or credentials.
type Ticket struct {
	Ledger   string `json:"ledger_id"`
	Sequence int    `json:"sequence"`
	Phase    int    `json:"phase"`
	Member   int    `json:"member"`
}

// Outcome distinguishes an unobserved result from a return or explicit refusal.
type Outcome string

const (
	Unknown  Outcome = "reserved-outcome-unknown"
	Returned Outcome = "returned"
	Refused  Outcome = "completion-refused"
)

// Receipt is a terminal observation from a provider-side source the caller
// trusts. It is neither a world receipt nor an authentication mechanism.
type Receipt struct {
	Ticket  Ticket  `json:"ticket"`
	Outcome Outcome `json:"outcome"`
}

// Call shows the result saved by the calling process, independent of the provider.
type Call struct {
	Ticket Ticket  `json:"ticket"`
	Local  Outcome `json:"local"`
}

// Snapshot contains the pinned budget and its ordered charged slots.
type Snapshot struct {
	Pin   Pin    `json:"pin"`
	Calls []Call `json:"calls"`
}

// Readback keeps local and provider observations separate.
type Readback struct {
	Call
	Provider Outcome `json:"provider,omitempty"`
}

// Create reserves a new, absent directory for one bound static roster. It
// never adopts an existing journal or enlarges its limit. Pass the same
// configuration used to bind the operator. Open, not Create, is the handoff
// path even if an expected ledger later appears to be missing.
func Create(directory string, binding *supervision.OperatorBinding, config supervision.Config, limit int) (*Ledger, error) {
	if binding == nil {
		return nil, supervision.ErrInvalid
	}
	identity := binding.Identity()
	roster, err := rosterForConfig(identity, config)
	if err != nil {
		return nil, err
	}
	bindingDigest, err := spec.CanonicalDigest(identity)
	if err != nil {
		return nil, err
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	pin := Pin{
		ID: hex.EncodeToString(id[:]), Binding: bindingDigest,
		Residents: len(config.Residents), Phases: config.PhaseLimit, Limit: limit,
	}
	if !pin.valid() {
		return nil, fmt.Errorf("%w: budget roster, horizon, or limit", supervision.ErrInvalid)
	}
	path, err := localPath(directory)
	if err != nil {
		return nil, err
	}
	if err := plainDirectory(filepath.Dir(path)); err != nil {
		return nil, err
	}
	if err := os.Mkdir(path, 0700); err != nil {
		return nil, fmt.Errorf("%w: new budget directory: %w", supervision.ErrConflict, err)
	}
	if err := writeNew(filepath.Join(path, headerName), pin.wire()); err != nil {
		return nil, errors.Join(supervision.ErrUnknown, err)
	}
	return &Ledger{directory: path, pin: pin, roster: roster}, nil
}

// Open checks the supplied external pin and the complete ledger without
// writing, resetting the budget, contacting a provider, or gaining world custody.
func Open(directory string, expected Pin) (*Ledger, error) {
	if !expected.valid() {
		return nil, fmt.Errorf("%w: missing or invalid budget pin", supervision.ErrInvalid)
	}
	path, err := localPath(directory)
	if err != nil {
		return nil, err
	}
	ledger := &Ledger{directory: path, pin: expected}
	if _, err := ledger.Inspect(); err != nil {
		return nil, err
	}
	return ledger, nil
}

// Pin returns the value the next operator needs to reopen this budget.
func (ledger *Ledger) Pin() Pin { return ledger.pin }

// Inspect returns a metadata-only view. A reservation with no result stays
// charged whether it reached the provider or the process stopped before entry.
func (ledger *Ledger) Inspect() (Snapshot, error) {
	if ledger == nil || !ledger.pin.valid() {
		return Snapshot{}, supervision.ErrInvalid
	}
	if err := plainDirectory(ledger.directory); err != nil {
		return Snapshot{}, err
	}
	entries, err := ledger.entries()
	if err != nil {
		return Snapshot{}, err
	}
	if _, err := matchFile(filepath.Join(ledger.directory, headerName), ledger.pin.wire()); err != nil {
		return Snapshot{}, err
	}
	delete(entries, headerName)
	snapshot := Snapshot{Pin: ledger.pin, Calls: []Call{}}
	for sequence := 1; sequence <= ledger.pin.Limit; sequence++ {
		ticket := ledger.pin.ticket(sequence)
		name := ticket.name()
		if !entries[name] {
			break
		}
		if _, err := matchFile(filepath.Join(ledger.directory, name), ticket.wire()); err != nil {
			return Snapshot{}, err
		}
		delete(entries, name)
		local := Unknown
		if result := name + ".result"; entries[result] {
			index, err := matchFile(filepath.Join(ledger.directory, result), ticket.result(Returned), ticket.result(Refused))
			if err != nil {
				return Snapshot{}, err
			}
			local = [...]Outcome{Returned, Refused}[index]
			delete(entries, result)
		}
		snapshot.Calls = append(snapshot.Calls, Call{Ticket: ticket, Local: local})
		if local != Returned {
			break
		}
	}
	if len(entries) != 0 {
		return Snapshot{}, fmt.Errorf("%w: unexpected, gapped, or out-of-order call evidence", supervision.ErrConflict)
	}
	return snapshot, nil
}

// Reconcile compares independent provider evidence with an existing bare slot.
// It does not match work across histories; use ReadWorkReceipt for that. A
// missing receipt does not resolve a locally unknown outcome. A matching
// receipt does not change the journal, unhold the world, or authorize a resend.
func (ledger *Ledger) Reconcile(ticket Ticket, receipt *Receipt) (Readback, error) {
	snapshot, err := ledger.Inspect()
	if err != nil {
		return Readback{}, err
	}
	if ticket.Sequence < 1 || ticket.Sequence > len(snapshot.Calls) || snapshot.Calls[ticket.Sequence-1].Ticket != ticket {
		return Readback{}, fmt.Errorf("%w: unrecognized call ticket", supervision.ErrConflict)
	}
	view := Readback{Call: snapshot.Calls[ticket.Sequence-1]}
	if receipt == nil {
		if view.Local == Unknown {
			return view, supervision.ErrUnknown
		}
		return view, nil
	}
	if receipt.Ticket != ticket || (receipt.Outcome != Returned && receipt.Outcome != Refused) ||
		(view.Local != Unknown && view.Local != receipt.Outcome) {
		return view, fmt.Errorf("%w: provider receipt conflicts with the call", supervision.ErrConflict)
	}
	view.Provider = receipt.Outcome
	return view, nil
}

func (snapshot Snapshot) dispatchable() error {
	if n := len(snapshot.Calls); n != 0 {
		switch snapshot.Calls[n-1].Local {
		case Unknown:
			return fmt.Errorf("%w: charged call %d has no local result", supervision.ErrUnknown, n)
		case Refused:
			return fmt.Errorf("%w: charged call %d ended in a provider refusal", supervision.ErrHeld, n)
		}
	}
	return nil
}

func (ledger *Ledger) reserve(sequence int) (Ticket, error) {
	snapshot, err := ledger.Inspect()
	if err != nil {
		return Ticket{}, err
	}
	if err := snapshot.dispatchable(); err != nil {
		return Ticket{}, err
	}
	if sequence != len(snapshot.Calls)+1 || sequence > ledger.pin.Limit {
		return Ticket{}, fmt.Errorf("%w: call sequence or limit", supervision.ErrConflict)
	}
	ticket := ledger.pin.ticket(sequence)
	// Competing processes may read the same prefix. Only one can create this
	// slot; everyone else refuses. A partial file never becomes a fresh slot.
	if err := writeNew(filepath.Join(ledger.directory, ticket.name()), ticket.wire()); err != nil {
		return Ticket{}, errors.Join(supervision.ErrUnknown, err)
	}
	return ticket, nil
}

func (ledger *Ledger) finish(ticket Ticket, outcome Outcome) error {
	path := filepath.Join(ledger.directory, ticket.name()+".result")
	if err := writeNew(path, ticket.result(outcome)); err != nil {
		return errors.Join(supervision.ErrUnknown, err)
	}
	return nil
}

func (pin Pin) valid() bool {
	digest, hasPrefix := strings.CutPrefix(string(pin.Binding), "sha256:")
	return lowerHex(pin.ID, 32) && hasPrefix && lowerHex(digest, 64) &&
		pin.Residents >= 2 && pin.Residents <= supervision.MaximumPopulationResidents &&
		pin.Phases >= 1 && pin.Phases <= supervision.MaximumPhases &&
		pin.Limit >= 1 && pin.Limit <= pin.Residents*pin.Phases
}

func lowerHex(text string, length int) bool {
	if len(text) != length {
		return false
	}
	for _, c := range text {
		if !(c >= '0' && c <= '9') && !(c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (pin Pin) wire() []byte {
	return fmt.Appendf(nil, "origin-call-budget/1\n%s\n%s\n%d\n%d\n%d\n", pin.ID, pin.Binding, pin.Residents, pin.Phases, pin.Limit)
}

func (pin Pin) ticket(sequence int) Ticket {
	return Ticket{Ledger: pin.ID, Sequence: sequence, Phase: (sequence-1)/pin.Residents + 1, Member: (sequence-1)%pin.Residents + 1}
}

func (ticket Ticket) name() string { return fmt.Sprintf("call-%04d", ticket.Sequence) }

func (ticket Ticket) wire() []byte {
	return fmt.Appendf(nil, "%s %d %d %d\n", ticket.Ledger, ticket.Sequence, ticket.Phase, ticket.Member)
}

func (ticket Ticket) result(outcome Outcome) []byte {
	return append(ticket.wire(), string(outcome)+"\n"...)
}

func localPath(path string) (string, error) {
	if path == "" {
		return "", supervision.ErrInvalid
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if volume := filepath.VolumeName(absolute); volume != "" && (len(volume) != 2 || volume[1] != ':') {
		return "", fmt.Errorf("%w: budget requires a local directory", supervision.ErrInvalid)
	}
	return absolute, nil
}

func plainDirectory(path string) error {
	parent := filepath.Dir(path)
	if parent != path {
		if err := plainDirectory(parent); err != nil {
			return err
		}
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: budget path component is not an ordinary directory: %q (%v)", supervision.ErrConflict, path, err)
	}
	return nil
}

func (ledger *Ledger) entries() (map[string]bool, error) {
	directory, err := os.Open(ledger.directory)
	if err != nil {
		return nil, err
	}
	bound := 2*ledger.pin.Limit + 1
	names, err := directory.Readdirnames(bound + 1)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	if err := errors.Join(err, directory.Close()); err != nil {
		return nil, err
	}
	if len(names) > bound {
		return nil, fmt.Errorf("%w: budget directory exceeds its entry bound", supervision.ErrConflict)
	}
	entries := make(map[string]bool, len(names))
	for _, name := range names {
		entries[name] = true
	}
	return entries, nil
}

func matchFile(path string, forms ...[]byte) (int, error) {
	var bound int
	for _, form := range forms {
		bound = max(bound, len(form))
	}
	original, err := os.Lstat(path)
	if err != nil || !original.Mode().IsRegular() || original.Size() > int64(bound) {
		return 0, fmt.Errorf("%w: missing or noncanonical call record %q", supervision.ErrConflict, filepath.Base(path))
	}
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	actual, err := file.Stat()
	if err != nil || !os.SameFile(original, actual) {
		return 0, errors.Join(supervision.ErrConflict, err, file.Close())
	}
	raw, err := io.ReadAll(io.LimitReader(file, int64(bound)+1))
	if err := errors.Join(err, file.Close()); err != nil {
		return 0, err
	}
	for index, form := range forms {
		if bytes.Equal(raw, form) {
			return index, nil
		}
	}
	return 0, fmt.Errorf("%w: noncanonical call record %q", supervision.ErrConflict, filepath.Base(path))
}

func writeNew(path string, wire []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	written, err := file.Write(wire)
	if err == nil && written != len(wire) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = file.Sync()
	}
	return errors.Join(err, file.Close())
}
