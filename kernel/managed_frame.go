package kernel

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	momentLogVersion = "origin.kernel.moments/1"
	frameFound       = "found"
	frameOpen        = "open"
	frameStarted     = "started"
	frameAck         = "ack"
)

type momentFrame struct {
	Version string                `json:"v"`
	Kind    string                `json:"kind"`
	Run     spec.RunID            `json:"run,omitempty"`
	Aion    spec.Hash             `json:"aion,omitempty"`
	Found   *chronos.PrefixAnchor `json:"found,omitempty"`
	Open    *FrozenMoment         `json:"open,omitempty"`
	ID      spec.Hash             `json:"id,omitempty"`
	Ack     *ManagedMomentCut     `json:"ack,omitempty"`
}

func encodeMomentFrame(frame momentFrame) ([]byte, error) {
	frame.Version = momentLogVersion
	raw, err := json.Marshal(frame)
	if err != nil {
		return nil, err
	}
	if len(raw) >= chronos.VERSE_LIMIT_BYTES {
		return nil, ErrManagedMomentCapacity
	}
	return append(raw, '\n'), nil
}

func requireManagedAckCapacity(frozen FrozenMoment, ordered []RankedPrayer) error {
	sha := spec.DigestOf(nil)
	widest := chronos.PrefixAnchor{PrefixRoot: sha, Position: ^spec.LedgerPosition(0), PayloadDigest: sha}
	outcomes := make([]MomentOutcome, len(ordered))
	for i, input := range ordered {
		outcomes[i] = MomentOutcome{IntentID: input.Prayer.IntentID, Status: "granted", Anchor: widest}
	}
	cut := ManagedMomentCut{
		ID: frozen.ID, Moment: frozen.Moment, Final: true, Completeness: MomentComplete,
		Anchor: widest, Outcomes: outcomes,
	}
	// "granted" is the longer outcome status. Use the real codec so
	// escaped IDs and outer framing consume the same budget as a real ACK.
	if _, err := encodeMomentFrame(momentFrame{Kind: frameAck, Ack: &cut}); err != nil {
		return fmt.Errorf("kernel: cannot encode the worst-case moment ACK: %w", err)
	}
	return nil
}

func managedOpenID(run spec.RunID, aion spec.Hash, frozen FrozenMoment) (spec.Hash, error) {
	frozen.ID = ""
	encoded, err := spec.CanonicalBytes(momentFrame{Version: momentLogVersion, Kind: frameOpen, Run: run, Aion: aion, Open: &frozen})
	if err != nil {
		return "", err
	}
	return spec.DigestOf(append([]byte("origin.kernel.moment.open/1\n"), encoded...)), nil
}

func restoreManagedRun(config ManagedRunConfig, writable bool) (_ *ManagedRun, err error) {
	return restoreManagedRunWithControl(config, writable, func(path string, flags int) (momentControl, error) {
		return os.OpenFile(path, flags, 0)
	})
}

func restoreManagedRunWithControl(config ManagedRunConfig, writable bool, openControl func(string, int) (momentControl, error)) (*ManagedRun, error) {
	return restoreManagedRunWith(config, writable, openControl, func(path string, referee chronos.AionReferee) (*chronos.Ledger, error) {
		return chronos.OpenAnchoredAionJournal(path, referee, false)
	})
}

func restoreManagedRunWith(config ManagedRunConfig, writable bool, openControl func(string, int) (momentControl, error), openStone func(string, chronos.AionReferee) (*chronos.Ledger, error)) (*ManagedRun, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	if writable {
		return restoreOwnedManagedRun(config, true, openControl, openStone)
	}
	var run *ManagedRun
	err := chronos.WithJournalReadOwnership(config.JournalPath, func() error {
		var err error
		run, err = restoreOwnedManagedRun(config, false, openControl, openStone)
		return err
	})
	if err != nil {
		return nil, err
	}
	return run, nil
}

func restoreOwnedManagedRun(config ManagedRunConfig, writable bool, openControl func(string, int) (momentControl, error), openStone func(string, chronos.AionReferee) (*chronos.Ledger, error)) (_ *ManagedRun, err error) {
	var stone *chronos.Ledger
	if writable {
		stone, err = openStone(config.JournalPath, raiseReferee(config.Realm))
	} else {
		stone, err = chronos.InspectAnchoredJournal(config.JournalPath)
	}
	if err != nil {
		return nil, err
	}
	var control momentControl
	keep := false
	defer func() {
		if !keep {
			if control != nil {
				err = errors.Join(err, control.Close())
			}
			err = errors.Join(err, stone.Release())
		}
	}()
	if writable {
		control, err = openControl(config.MomentPath, os.O_RDWR|os.O_APPEND)
	} else {
		// Windows needs write access to flush existing bytes. Inspection
		// performs only reads and Sync while the native read owner fences
		// all legitimate journal writers.
		control, err = openControl(config.MomentPath, os.O_RDWR)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: managed moment evidence is unavailable: %w", ErrManagedMomentHeld, err)
	}
	rt, err := NewRuntime(config.Realm, config.Run, config.Resident, config.Bindings)
	if err != nil {
		return nil, err
	}
	verification, err := stone.Verify(rt, config.Realm.GenesisCheckpoint())
	if err != nil {
		return nil, fmt.Errorf("%w: native journal verification: %w", ErrManagedMomentHeld, err)
	}
	if !verification.Verified() {
		return nil, fmt.Errorf("%w: native journal verification: %v", ErrManagedMomentHeld, verification.Divergence)
	}
	if writable {
		// Verified native bytes may have survived a failed press. Fence the
		// owned append journal before using them to restore moment evidence.
		if err := stone.Sync(); err != nil {
			return nil, fmt.Errorf("%w: recovered native journal durability: %w", ErrManagedMomentHeld, err)
		}
	}
	r := &ManagedRun{runtime: rt, stone: stone, verification: verification}
	if err := r.readFrames(control); err != nil {
		return nil, fmt.Errorf("%w: moment journal: %w", ErrManagedMomentHeld, err)
	}
	// A complete line can survive the process whose Sync failed. A new
	// fence on this descriptor is required before any restored cut escapes.
	if err := control.Sync(); err != nil {
		return nil, fmt.Errorf("%w: recovered moment journal durability: %w", ErrManagedMomentHeld, err)
	}
	if !r.state.Started {
		if err := rt.requireResumeMomentAdmission(); err != nil {
			return nil, err
		}
		if writable {
			if err := adoptPersistentStone(rt, stone, verification); err != nil {
				return nil, err
			}
			r.verification = nil
		}
	}
	if writable {
		r.control = control
		keep = true
	}
	return r, nil
}

func (r *ManagedRun) readFrames(control io.Reader) error {
	reader := bufio.NewReader(control)
	found := false
	for {
		line, err := readMomentLine(reader)
		if errors.Is(err, io.EOF) && len(line) == 0 {
			break
		}
		if err != nil {
			return fmt.Errorf("moment journal frame is unclosed or exceeds the byte limit: %w", err)
		}
		var frame momentFrame
		if err := json.Unmarshal(line, &frame); err != nil {
			return err
		}
		want, err := encodeMomentFrame(frame)
		if err != nil || !bytes.Equal(want, line) {
			return errors.New("moment journal frame is not an exact version 1 record")
		}
		if frame.Kind == frameFound {
			if found || frame.Found == nil || frame.Run != r.runtime.run || frame.Aion != r.runtime.Scripture() {
				return errors.New("unexpected or mismatched moment journal birth")
			}
			anchor, err := r.stone.PrefixAnchor(1)
			if err != nil || anchor != *frame.Found {
				return errors.New("moment journal birth does not match the native journal")
			}
			r.state.Head = anchor
			r.state.Completeness = MomentUnknown
			found = true
			continue
		}
		if !found {
			return errors.New("moment journal is missing birth")
		}
		if err := r.readTransition(frame); err != nil {
			return err
		}
	}
	if !found {
		return errors.New("moment journal is empty")
	}
	head, err := r.stone.PrefixAnchor(spec.LedgerPosition(r.stone.DeedCount()))
	if err != nil {
		return err
	}
	if !r.state.Started && head != r.state.Head {
		return errors.New("native history advanced without a matching started frame")
	}
	if r.state.Started {
		r.state.Head = head
		r.state.Completeness = r.observeAttempt()
	}
	return nil
}

func readMomentLine(reader *bufio.Reader) ([]byte, error) {
	part, err := reader.ReadSlice('\n')
	if !errors.Is(err, bufio.ErrBufferFull) {
		return part, err
	}
	var line []byte
	for {
		if len(part) > chronos.VERSE_LIMIT_BYTES-len(line) {
			return nil, errors.New("moment frame exceeds the journal byte limit")
		}
		line = append(line, part...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, err
		}
		part, err = reader.ReadSlice('\n')
	}
}

func (r *ManagedRun) readTransition(frame momentFrame) error {
	switch frame.Kind {
	case frameOpen:
		if frame.Open == nil || r.state.Open != nil || frame.Open.Prior != r.state.Head {
			return errors.New("moment open is not tied to the preceding settled cut")
		}
		frozen := frame.Open
		_, inputs, err := ownManagedInputs(frozen.Inputs)
		if err != nil || inputs != frozen.InputsDigest || len(frozen.Drivers) != len(frozen.DriverIDs) {
			return errors.New("moment open input manifest does not match its commitment")
		}
		for index, driver := range frozen.Drivers {
			want, err := deriveDriverPrayerID(r.runtime.run, spec.DriverID(frozen.DriverIDs[index]), frozen.Moment)
			if err != nil || driver.IntentID != want {
				return errors.New("moment driver commitment names another emitted intent")
			}
		}
		drivers, err := spec.CanonicalDigest(frozen.Drivers)
		if err != nil || drivers != frozen.DriversDigest {
			return errors.New("moment open driver manifest does not match its commitment")
		}
		id, err := managedOpenID(r.runtime.run, r.runtime.Scripture(), *frozen)
		if err != nil || id != frozen.ID {
			return errors.New("moment open frame ID does not bind the full manifest")
		}
		clock := r.runtime.declaration.Time.Clock
		moment := clock.Start
		if r.state.Latest != nil {
			if r.state.Latest.Moment == clock.End {
				return errors.New("moment opens beyond the declared clock")
			}
			moment = r.state.Latest.Moment + 1
		}
		if moment != frozen.Moment {
			return errors.New("moment open does not follow its preceding cut")
		}
		r.state.Open = frozen
		r.state.Completeness = MomentIncomplete
	case frameStarted:
		if r.state.Open == nil || frame.ID != r.state.Open.ID || r.state.Started {
			return errors.New("moment start does not name the unstarted frozen plan")
		}
		r.state.Started = true
		r.state.Completeness = MomentUnknown
	case frameAck:
		if !r.state.Started || frame.Ack == nil {
			return errors.New("moment ACK lacks the started plan")
		}
		ack := frame.Ack
		open := r.state.Open
		anchor, err := r.stone.PrefixAnchor(ack.Anchor.Position)
		if err != nil || anchor != ack.Anchor || ack.ID != open.ID || ack.Moment != open.Moment ||
			!ack.Final || ack.Completeness != MomentComplete {
			return errors.New("moment ACK does not bind the complete native cut")
		}
		outcomes, completeness, err := frozenOutcomes(r.stone, *open, ack.Anchor.Position)
		if err != nil || completeness != MomentComplete || !reflect.DeepEqual(outcomes, ack.Outcomes) {
			return errors.New("moment ACK outcomes do not match the native journal")
		}
		r.acceptAck(ack)
	default:
		return fmt.Errorf("unsupported moment journal frame %q", frame.Kind)
	}
	return nil
}

func (r *ManagedRun) acceptAck(cut *ManagedMomentCut) {
	if r.settled == nil {
		r.settled = make(map[spec.Hash]ManagedMomentCut)
	}
	r.settled[cut.ID] = *cut
	r.state.Latest = cut
	r.state.Head = cut.Anchor
	r.state.Open = nil
	r.state.Started = false
	r.state.Completeness = MomentComplete
	r.planned = nil
}
