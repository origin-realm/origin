// Package legacyworld continues the recorded spatial state of a legacy
// Will/Delta world. It does not replay old canons, resume a scheduler, or
// confer Realm authority on old records.
package legacyworld

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/origin-realm/origin"
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/logos/canons"
	"github.com/origin-realm/origin/proto/spec"
)

// Report binds a reconstructed prefix and audited exploration suffix to the
// exact inspected files. Verified does not attest old adjudications.
type Report struct {
	SourceSHA256     spec.Hash       `json:"source_sha256"`
	SourceBytes      int64           `json:"source_bytes"`
	OutputSHA256     spec.Hash       `json:"output_sha256"`
	OutputBytes      int64           `json:"output_bytes"`
	SourceDecrees    int             `json:"source_decrees"`
	ContinuedDecrees int             `json:"continued_decrees"`
	Resident         origin.Sigil    `json:"resident"`
	FromMoment       origin.Moment   `json:"from_moment"`
	ThroughMoment    origin.Moment   `json:"through_moment"`
	Before           origin.Position `json:"before"`
	After            origin.Position `json:"after"`
	Verified         bool            `json:"verified"`
	Scope            string          `json:"scope"`
	ContinuationRule string          `json:"continuation_rule"`
	NotRestored      []string        `json:"not_restored"`
}

// Continue creates a new journal with the exact normalized legacy prefix and
// adds one exploration step per moment. It never opens source for writing and
// will not replace an existing destination, even if it aliases source.
func Continue(source, destination, worldDir string, steps int) (Report, error) {
	if steps < 1 {
		return Report{}, errors.New("give a positive number of movement steps")
	}
	history, err := readLegacyWorld(source)
	if err != nil {
		return Report{}, err
	}
	envelope, err := genesis.LoadEnvelope(worldDir)
	if err != nil {
		return Report{}, fmt.Errorf("read the legacy tier envelope from the world directory: %w", err)
	}

	// Create a private sibling; chronos can append there without risking an
	// existing path. Install the completed file without replacing anything.
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return Report{}, fmt.Errorf("create continuation (use a fresh output path): %w", err)
	}
	dir, err := os.MkdirTemp(filepath.Dir(destination), ".legacy-world-")
	if err != nil {
		return Report{}, fmt.Errorf("create staging directory for continuation: %w", err)
	}
	defer os.Remove(dir)
	stage := filepath.Join(dir, "world.jsonl")
	defer os.Remove(stage)
	if err := copyPrefix(source, stage, history.evidence); err != nil {
		return Report{}, err
	}
	if err := appendMoves(stage, history, envelope, steps); err != nil {
		return Report{}, err
	}
	result, err := verify(history, stage, envelope)
	if err != nil {
		return Report{}, err
	}
	if err := os.Link(stage, destination); err != nil {
		return Report{}, fmt.Errorf("publish continuation without overwriting; use a fresh path on a volume that supports hard links: %w", err)
	}
	return result, nil
}

// Verify reopens the old and continued histories read-only, checks the exact
// prefix, and independently reruns the supported new petitions under Motion.
func Verify(source, destination, worldDir string) (Report, error) {
	history, err := readLegacyWorld(source)
	if err != nil {
		return Report{}, err
	}
	envelope, err := genesis.LoadEnvelope(worldDir)
	if err != nil {
		return Report{}, fmt.Errorf("read the legacy tier envelope from the world directory: %w", err)
	}
	return verify(history, destination, envelope)
}

func copyPrefix(source, stage string, expected chronos.JournalEvidence) (err error) {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, in.Close()) }()
	out, err := os.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	meter := sha256.New()
	if _, err := io.CopyN(io.MultiWriter(out, meter), in, expected.Bytes); err != nil {
		return fmt.Errorf("copy inspected legacy prefix: %w", err)
	}
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if info.Size() != expected.Bytes || spec.Hash("sha256:"+hex.EncodeToString(meter.Sum(nil))) != expected.SHA256 {
		return errors.New("legacy input changed after inspection; retry with a quiescent copy")
	}
	return out.Sync()
}

func appendMoves(path string, history legacyWorld, envelope *genesis.Envelope, steps int) (err error) {
	if uint64(steps) > math.MaxUint64-uint64(history.moment) {
		return errors.New("movement steps would advance past the legacy clock's maximum")
	}
	writer, err := chronos.OpenPersistentLedger(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, writer.Release()) }()
	world, resident, err := history.restore(envelope, writer)
	if err != nil {
		return err
	}
	for step := 0; step < steps; step++ {
		will := movement(resident, world.Elapse())
		will.Sigil = origin.MintSigil()
		will.SubmittedAt = time.Now().UTC()
		if _, err := move(world, will); err != nil {
			return fmt.Errorf("step %d: %w", step+1, err)
		}
	}
	return nil
}

func movement(resident origin.Sigil, moment origin.Moment) *origin.Will {
	return &origin.Will{
		Petitioner: resident, Verb: "explore", Targets: []origin.Sigil{},
		Substance: map[string]any{"dx": float64(1)}, Moment: moment,
	}
}

func move(world *genesis.Sovereign, will *origin.Will) (*origin.Decree, error) {
	decree, err := world.Petition(will)
	if err != nil {
		return nil, err
	}
	if decree.Verdict != origin.VerdictGranted || len(decree.Deltas) != 1 {
		return nil, errors.New("the movement was not granted with one spatial change")
	}
	delta := decree.Deltas[0]
	before, beforeOK := delta.Before.(origin.Position)
	after, afterOK := delta.After.(origin.Position)
	if delta.Component != "position" || !beforeOK || !afterOK || before == after {
		return nil, errors.New("the movement did not change position")
	}
	return decree, nil
}

func (h legacyWorld) restore(envelope *genesis.Envelope, writer genesis.Inscriber) (*genesis.Sovereign, origin.Sigil, error) {
	world, err := genesis.EnthroneFromLegacyState(h.moment, h.beings, writer)
	if err != nil {
		return nil, "", err
	}
	world.BindEnvelope(envelope)
	world.Ordain(&explore{})
	for _, being := range h.beings {
		// The historical combat can dissolve fallen units, but that action is
		// not guaranteed to have been written at the last cut.
		if health, known := canons.ToFloat(being.Components["health"].Value); known && health <= 0 {
			continue
		}
		if _, ok := being.Components["position"].Value.(origin.Position); !ok {
			continue
		}
		if tier, known := being.Components["tier"].Value.(string); !known || tier == "" {
			continue // do not infer permission from an unrecorded tier
		}
		if err := envelope.Enforce(being, "explore"); err == nil {
			return world, being.Sigil, nil
		}
	}
	return nil, "", errors.New("no surviving resident with a recorded tier and position may explore under the supplied tier envelope; inspect the old journal and world")
}

// The current canonical tier-7 envelope allows "explore", not "move". An
// exploration step here is one Motion displacement with its existing speed
// limit; it does not simulate an old model's geography, intent or battle plan.
type explore struct{ canons.Motion }

func (*explore) Name() string      { return "explore" }
func (*explore) Governs() []string { return []string{"explore"} }

func (e *explore) Adjudicate(f *genesis.Firmament, will *origin.Will, moment origin.Moment) (*origin.Decree, error) {
	decree, err := e.Motion.Adjudicate(f, will, moment)
	if err == nil {
		decree.Verb = will.Verb
		decree.Canon = e.Name()
		// The legacy writer renders an empty causal list as null.
		decree.Ancestry = nil
	}
	return decree, err
}
