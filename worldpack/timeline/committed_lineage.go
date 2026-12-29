package timeline

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sort"

	"github.com/origin-realm/origin/proto/spec"
)

const maxPortableLineage = 16 // including the selected history

// CaptureLineage verifies a committed modern history and the exact ordered
// list of authorized sibling names, from its direct parent back to the root.
// It preserves the selected cut and returns only inherited ancestor cuts in
// the same order. A cut before an ancestor's own fork is not portable here.
func (s *Session) CaptureLineage(dir string, parents ...string) ([]*Committed, error) {
	return s.captureLineage(dir, "", parents...)
}

// CaptureLineageAt verifies the same authorized lineage as CaptureLineage,
// then projects the selected history through the last native event at the
// requested step.
// The returned leaf retains the source cut pin for the original physical head.
func (s *Session) CaptureLineageAt(dir string, at int, parents ...string) ([]*Committed, error) {
	if at < 0 {
		return nil, errors.New("timeline: portable lineage cut requires a non-negative step")
	}
	captures, err := s.CaptureLineage(dir, parents...)
	if err != nil {
		return nil, err
	}
	leaf := captures[0]
	view := leaf.view
	if view.cut.Fork != nil && at < view.cut.Fork.At {
		return nil, errors.New("timeline: portable lineage cannot cut a leaf before its own fork")
	}
	position, err := view.boundary(at)
	if err != nil {
		return nil, err
	}
	anchor, err := view.stone.PrefixAnchor(spec.LedgerPosition(position))
	if err != nil {
		return nil, err
	}
	leaf.view, err = projectCommittedCut(view, at, position, string(anchor.PrefixRoot))
	if err != nil {
		return nil, err
	}
	return captures, nil
}

// CaptureLineageWithParentHead also carries the exact physical head of the
// named direct parent. Every other ancestor is still an inherited cut.
func (s *Session) CaptureLineageWithParentHead(dir, direct string, parents ...string) ([]*Committed, error) {
	if direct == "" || len(parents) == 0 || direct != parents[0] {
		return nil, errors.New("timeline: a full head requires the explicitly authorized direct parent")
	}
	return s.captureLineage(dir, direct, parents...)
}

func (s *Session) captureLineage(dir, directHead string, parents ...string) ([]*Committed, error) {
	if len(parents) >= maxPortableLineage {
		return nil, errors.New("timeline: too many histories in a portable lineage")
	}
	dir, err := portableAbsolutePath(dir)
	if err != nil {
		return nil, err
	}
	root := filepath.Dir(dir)
	names := append([]string{filepath.Base(dir)}, parents...)
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if !validName(name) || !filepath.IsLocal(name) {
			return nil, errors.New("timeline: lineage requires portable sibling names")
		}
		key, err := pathKey(filepath.Join(root, name))
		if err != nil {
			return nil, err
		}
		if seen[key] {
			return nil, errors.New("timeline: repeated history in portable lineage")
		}
		seen[key] = true
	}

	captures := make([]*Committed, 0, len(names))
	identities := make([]os.FileInfo, 0, len(names))
	var visit func(int, *Committed) error
	visit = func(index int, child *Committed) error {
		historyDir := filepath.Join(root, names[index])
		identity, err := portableDirectory(historyDir)
		if err != nil {
			return err
		}
		for _, earlier := range identities {
			if os.SameFile(identity, earlier) {
				return errors.New("timeline: portable lineage aliases an earlier history")
			}
		}
		identities = append(identities, identity)
		return withPortableCommitted(historyDir, []*Session{s}, true, func(current *Committed) error {
			if child != nil {
				fork := *child.view.cut.Fork
				if err := checkParentBoundary(current.view, fork); err != nil {
					return err
				}
				if err := matchParentDeeds(child.view, current.view, fork); err != nil {
					return err
				}
				inherited, err := inheritedCommittedCut(current.view, fork)
				if err != nil {
					return err
				}
				if index != 1 || directHead == "" {
					current.view = inherited
				}
			}
			captures = append(captures, current)
			next, fork := index+1, current.view.cut.Fork
			if fork == nil {
				if next != len(names) {
					return errors.New("timeline: extra parent authorization beyond the lineage root")
				}
			} else {
				// A recorded sibling is a proof, not authority to access
				// its path. Only the next exact user-supplied name can open.
				if next == len(names) || fork.Source != names[next] {
					return errors.New("timeline: the recorded direct parent was not explicitly authorized")
				}
				if err := visit(next, current); err != nil {
					return err
				}
			}
			finish, err := portableDirectory(historyDir)
			if err != nil {
				return err
			}
			if !os.SameFile(identity, finish) {
				return errors.New("timeline: portable lineage directory changed during capture")
			}
			return nil
		})
	}
	if err := visit(0, nil); err != nil {
		return nil, err
	}
	return captures, nil
}

// MatchesPhysicalSource reports whether this export cut is the entire
// physical source verified by another capture, even when that capture
// projects an ancestor. The marker binds root, step, position and byte count.
func (c *Committed) MatchesPhysicalSource(other *Committed) bool {
	return c != nil && other != nil && len(c.view.marker) != 0 && bytes.Equal(c.view.marker, other.sourceMarker)
}

// The edge must already have matched the parent's verified boundary and deeds.
// Preserve the parent's own native fork; a request before it cannot be cut by
// this API without changing which history that parent represents.
func inheritedCommittedCut(view verifiedView, fork forkPoint) (verifiedView, error) {
	if view.cut.Fork != nil && fork.At < view.cut.Fork.At {
		return verifiedView{}, errors.New("timeline: portable lineage cannot cut a parent before its own fork")
	}
	return projectCommittedCut(view, fork.At, fork.SourcePosition, fork.Parent)
}

// The caller has already verified that this whole boundary retains the
// history's native identity. Only the returned view's headers are changed.
func projectCommittedCut(view verifiedView, step, position int, root string) (verifiedView, error) {
	if position == view.cut.Position {
		return view, nil
	}
	prefix, err := prefixAt(view.raw, position)
	if err != nil {
		return verifiedView{}, err
	}
	view.cut.Step, view.cut.Position = step, position
	view.cut.Bytes, view.cut.Root = int64(len(prefix)), root
	marker, err := encodeCut(view.cut)
	if err != nil {
		return verifiedView{}, err
	}
	view.marker, view.raw = marker, bytes.Clone(prefix)
	events := sort.Search(len(view.history.Events), func(i int) bool {
		return view.history.Events[i].Position > position
	})
	view.history.Events = view.history.Events[:events]
	view.history.States = view.history.States[:step+1]
	view.history.Digest = root
	return view, nil
}
