package timeline

import (
	"errors"
	"path/filepath"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// GenesisChange is the single optional native change at a genesis boundary.
// Parent is only the name inscribed in the native prayer, not a path to open.
// Change carries the exact original JSON bytes as a string.
type GenesisChange struct {
	Parent string `json:"parent"`
	Change string `json:"change"`
}

// ReplayDefaultRoot re-creates a small, closed native transcript in memory:
// genesis, at most one branch at step zero, then only default inputs. Callers
// must compare the result to an independently verified physical journal root.
func (s *Session) ReplayDefaultRoot(steps int, genesis *GenesisChange) (spec.Hash, error) {
	r := s.rule
	if !r.modern() || s.legacyV1 || steps < 1 || steps > 64 {
		return "", errors.New("timeline: expected a bounded modern default transcript")
	}
	if err := r.check("in-memory", steps); err != nil {
		return "", err
	}
	if s.replay != nil {
		r.Advance = s.replay()
	}
	_, hosted, err := r.prepare()
	if err != nil {
		return "", err
	}
	stone := chronos.NewAionLedger(hosted.Realm())
	runtime, err := hosted.NewRuntimeOnStone(r.runID(), r.console().self, stone)
	if err != nil {
		return "", err
	}
	if _, err := runtime.Begin(); err != nil {
		return "", err
	}
	position := 1
	if genesis != nil {
		root, err := chronos.NativeJournalRoot(stone.DeedsFrom(0))
		if err != nil {
			return "", err
		}
		point := forkPoint{At: 0, Parent: string(root), Source: genesis.Parent, SourcePosition: position, Change: genesis.Change}
		if !point.valid(r.Steps) || !filepath.IsLocal(point.Source) || len(point.Change) > 256 {
			return "", errors.New("timeline: invalid genesis change for default transcript")
		}
		if _, err := adjudicate(runtime, r, position, &point, nil, false); err != nil {
			return "", err
		}
		position += deedsPerMoment
	}
	for step := 1; step <= steps; step++ {
		if _, err := adjudicate(runtime, r, position, nil, []byte("{}"), false); err != nil {
			return "", err
		}
		position += deedsPerMoment
	}
	return chronos.NativeJournalRoot(stone.DeedsFrom(0))
}
