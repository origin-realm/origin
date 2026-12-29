package legacyworld

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"

	"github.com/origin-realm/origin"
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

func verify(history legacyWorld, path string, envelope *genesis.Envelope) (Report, error) {
	ledger, observed, err := chronos.InspectJournalWithEvidence(path)
	if err != nil {
		return Report{}, err
	}
	if err := checkPrefix(path, history.evidence, observed); err != nil {
		return Report{}, err
	}
	chronicle, err := legacyChronicle(ledger, path)
	if err != nil {
		return Report{}, err
	}
	decrees := chronicle.Decrees()
	steps := len(decrees) - history.count
	if steps <= 0 || uint64(steps) > math.MaxUint64-uint64(history.moment) {
		return Report{}, errors.New("continuation must contain new movement steps within the legacy clock")
	}
	world, resident, err := history.restore(envelope, nil)
	if err != nil {
		return Report{}, err
	}
	before := position(world, resident)
	seenWill := make(map[origin.Sigil]bool, steps)
	for i, recorded := range decrees[history.count:] {
		if err := replayMove(world, resident, ledger, recorded, seenWill); err != nil {
			return Report{}, fmt.Errorf("continuation verse %d: %w", history.count+i+1, err)
		}
	}
	return Report{
		SourceSHA256: history.evidence.SHA256, SourceBytes: history.evidence.Bytes,
		OutputSHA256: observed.SHA256, OutputBytes: observed.Bytes,
		SourceDecrees: history.count, ContinuedDecrees: steps, Resident: resident,
		FromMoment: history.moment, ThroughMoment: world.Moment(),
		Before: before, After: position(world, resident),
		Scope: "legacy-state-and-motion", Verified: true,
		ContinuationRule: "exploration-step/1",
		NotRestored: []string{
			"historical rules and original decisions were not re-executed",
			"genesis did not store archetypes",
			"no active scheduler, provider memory, or unrecorded clock state was resumed",
		},
	}, nil
}

func replayMove(world *genesis.Sovereign, resident origin.Sigil, ledger *chronos.Ledger, recorded *origin.Decree, seenWill map[origin.Sigil]bool) error {
	will, err := ledger.RecallWill(recorded.Seal)
	if err != nil {
		return fmt.Errorf("missing movement petition: %w", err)
	}
	if will.Sigil == "" || seenWill[will.Sigil] || will.SubmittedAt.IsZero() || recorded.Enacted.IsZero() {
		return errors.New("movement lacks a unique petition identity or recorded timestamp")
	}
	seenWill[will.Sigil] = true
	expected := movement(resident, world.Elapse())
	expected.Sigil, expected.SubmittedAt = will.Sigil, will.SubmittedAt
	if err := equalJSON(will, expected); err != nil {
		return errors.New("recorded petition does not match the supported movement")
	}
	recomputed, err := move(world, expected)
	if err != nil {
		return err
	}
	// Legacy identifiers and enacted timestamps are generated, not replayed
	// by the Motion canon. Compare all other fields, including the before and
	// after values, world moment, verdict, authorship and recorded will link.
	recomputed.Seal, recomputed.Enacted = recorded.Seal, recorded.Enacted
	if err := equalJSON(recorded, recomputed); err != nil {
		return errors.New("recorded decree disagrees with the movement law")
	}
	return nil
}

func position(world *genesis.Sovereign, resident origin.Sigil) origin.Position {
	return world.Firmament().Behold(resident).Components["position"].Value.(origin.Position)
}

func checkPrefix(path string, base, raised chronos.JournalEvidence) (err error) {
	if raised.Bytes <= base.Bytes {
		return errors.New("output does not contain the complete original prefix and a suffix")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	prefix, entire := sha256.New(), sha256.New()
	if _, err := io.CopyN(io.MultiWriter(entire, prefix), file, base.Bytes); err != nil {
		return fmt.Errorf("read continuation prefix: %w", err)
	}
	if spec.Hash("sha256:"+hex.EncodeToString(prefix.Sum(nil))) != base.SHA256 {
		return errors.New("continuation prefix differs from the normalized legacy source")
	}
	if _, err := io.CopyN(entire, file, raised.Bytes-base.Bytes); err != nil {
		return fmt.Errorf("read continuation suffix: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() != raised.Bytes || spec.Hash("sha256:"+hex.EncodeToString(entire.Sum(nil))) != raised.SHA256 {
		return errors.New("continued journal changed after inspection; retry with a quiescent copy")
	}
	return nil
}
