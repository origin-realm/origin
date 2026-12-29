// Package dlc records local artifact custody and checks immutable generation
// pins and retains verified bytes. It does not grant authority or execute modules.
package dlc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/chronos"
)

// Stage is a monotone registry disposition, not a world or execution state.
type Stage string

const (
	Proposed  Stage = "proposed"
	Reviewed  Stage = "reviewed"
	Approved  Stage = "approved"
	Activated Stage = "activated"
	Revoked   Stage = "revoked"
)

// Artifact holds the digests of a module and its engine build identity.
// Registry entries alone do not establish that those bytes are archived.
type Artifact struct {
	Module bridge.Digest `json:"module"`
	Engine bridge.Digest `json:"engine"`
}

// Entry reports the immutable artifact references and current disposition for
// a generation. Revocation never removes the references.
type Entry struct {
	Generation bridge.Digest
	Artifacts  []Artifact
	Stage      Stage
}

// Registry owns one trusted local journal until Close. Use the same path for
// all access; do not replace, move, or link the journal or its owner sidecar
// while it is in use.
type Registry struct {
	mu      sync.RWMutex
	file    *os.File
	owner   *chronos.Ledger
	entries map[bridge.Digest]Entry
	tainted bool
}

// Propose binds an externally sealed generation digest to an immutable,
// sorted set of artifact references. An empty set can name an empty library.
// A generation digest cannot be reused, even after revocation.
func (r *Registry) Propose(ctx context.Context, generation bridge.Digest, artifacts []Artifact) error {
	refs := append([]Artifact(nil), artifacts...)
	slices.SortFunc(refs, compareArtifact)
	return r.commit(ctx, event{Generation: generation, Stage: Proposed, Artifacts: refs})
}

// Transition records the next disposition. A generation may be revoked from
// any registered stage. Transition never changes its artifact references.
func (r *Registry) Transition(ctx context.Context, generation bridge.Digest, stage Stage) error {
	if stage == Proposed {
		return fmt.Errorf("%w: use Propose to register a generation", bridge.ErrConflict)
	}
	return r.commit(ctx, event{Generation: generation, Stage: stage})
}

// Lookup returns a detached copy of a recorded entry, including revoked
// entries. It neither writes the journal nor creates a generation.
func (r *Registry) Lookup(ctx context.Context, generation bridge.Digest) (Entry, bool, error) {
	if err := generation.Validate(); err != nil {
		return Entry{}, false, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if err := r.ready(ctx); err != nil {
		return Entry{}, false, err
	}
	entry, found := r.entries[generation]
	entry.Artifacts = slices.Clone(entry.Artifacts)
	return entry, found, nil
}

// CheckGeneration is the read-only live-freeze gate. The authority supplies
// the run's own birth pin; this gate neither substitutes a generation nor
// changes the pin. Activating a new generation leaves other activated
// generations available until they are explicitly revoked.
func (r *Registry) CheckGeneration(ctx context.Context, _ bridge.RunRef, _ uint64, generation bridge.Digest) error {
	stage, err := r.generationStage(ctx, generation)
	if err != nil {
		return err
	}
	if stage != Activated {
		return fmt.Errorf("%w: generation %s is not activated", bridge.ErrConflict, generation)
	}
	return nil
}

// CheckBirthGeneration admits a generation at Approved or Activated. This
// read-only decision does not activate the generation or gate historical reads.
func (r *Registry) CheckBirthGeneration(ctx context.Context, _ bridge.RunRef, generation bridge.Digest) error {
	stage, err := r.generationStage(ctx, generation)
	if err != nil {
		return err
	}
	if stage != Approved && stage != Activated {
		return fmt.Errorf("%w: generation %s is not approved for birth", bridge.ErrConflict, generation)
	}
	return nil
}

func (r *Registry) generationStage(ctx context.Context, generation bridge.Digest) (Stage, error) {
	if err := generation.Validate(); err != nil {
		return "", err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if err := r.ready(ctx); err != nil {
		return "", err
	}
	return r.entries[generation].Stage, nil
}

// Close closes the journal before releasing its exclusive owner.
func (r *Registry) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file == nil {
		return nil
	}
	err := r.file.Close()
	r.file = nil
	return errors.Join(err, r.owner.Release())
}

func (r *Registry) ready(ctx context.Context) error {
	if r.file == nil {
		return os.ErrClosed
	}
	if r.tainted {
		return bridge.ErrUnknownOutcome
	}
	return ctx.Err()
}

func compareArtifact(a, b Artifact) int {
	if order := cmp.Compare(a.Module, b.Module); order != 0 {
		return order
	}
	return cmp.Compare(a.Engine, b.Engine)
}

// nextEntry uses the same reducer for replay and writes, without mutating the
// existing entry before the journal acknowledges the change.
func (r *Registry) nextEntry(record event) (Entry, error) {
	if err := record.Generation.Validate(); err != nil {
		return Entry{}, err
	}
	previous, exists := r.entries[record.Generation]
	if record.Stage == Proposed && !exists {
		for i, artifact := range record.Artifacts {
			if err := errors.Join(artifact.Module.Validate(), artifact.Engine.Validate()); err != nil {
				return Entry{}, err
			}
			if i > 0 && compareArtifact(record.Artifacts[i-1], artifact) >= 0 {
				return Entry{}, fmt.Errorf("%w: artifact references must be sorted and unique", bridge.ErrConflict)
			}
		}
		return Entry{Generation: record.Generation, Stage: Proposed, Artifacts: record.Artifacts}, nil
	}
	valid := (record.Stage == Reviewed && previous.Stage == Proposed) ||
		(record.Stage == Approved && previous.Stage == Reviewed) ||
		(record.Stage == Activated && previous.Stage == Approved) ||
		(record.Stage == Revoked && exists && previous.Stage != Revoked)
	if !valid || len(record.Artifacts) != 0 {
		return Entry{}, fmt.Errorf("%w: generation %s cannot go from %q to %q",
			bridge.ErrConflict, record.Generation, previous.Stage, record.Stage)
	}
	previous.Stage = record.Stage
	return previous, nil
}
