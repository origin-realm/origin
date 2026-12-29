package entry

import (
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/worldpack/timeline"
)

type carrySelection struct {
	names      []string // selected leaf, then each explicitly authorized parent
	lineage    bool
	parentHead string
	at         *int
}

func cleanCarryLocations(locations ...*string) error {
	for _, location := range locations {
		path := filepath.FromSlash(*location)
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return bad("carry requires an explicitly selected absolute local path; . and .. or redundant path separators are not accepted")
		}
		*location = path
	}
	return nil
}

func (sel carrySelection) capture(session *timeline.Session, books string) ([]*timeline.Committed, error) {
	leaf := filepath.Join(books, sel.names[0])
	if sel.at != nil {
		return session.CaptureLineageAt(leaf, *sel.at, sel.names[1:]...)
	}
	if sel.parentHead != "" {
		return session.CaptureLineageWithParentHead(leaf, sel.parentHead, sel.names[1:]...)
	}
	if sel.lineage {
		return session.CaptureLineage(leaf, sel.names[1:]...)
	}
	committed, err := timeline.CaptureCommitted(leaf, session)
	if err != nil {
		return nil, err
	}
	return []*timeline.Committed{committed}, nil
}

func (sel carrySelection) sourcePaths(books string) []string {
	paths := make([]string, 0, len(sel.names)+1)
	for _, name := range sel.names {
		paths = append(paths, filepath.Join(books, name))
	}
	return paths
}

func (sel carrySelection) writeHistories(stage, world string, captured []*timeline.Committed) (string, error) {
	root := filepath.Join(stage, "histories")
	books := filepath.Join(root, world)
	for _, dir := range []string{root, books} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return "", err
		}
	}
	for i, history := range captured {
		if err := history.WriteNew(filepath.Join(books, sel.names[i])); err != nil {
			return "", err
		}
	}
	return root, nil
}

func (sel carrySelection) verifyCopies(session *timeline.Session, books string, original []*timeline.Committed) ([]*timeline.Committed, error) {
	// Unlike the source, the staged leaf must physically end at the
	// selected cut; do not project away any unexpected staged suffix.
	sel.at = nil
	staged, err := sel.capture(session, books)
	if err != nil {
		return nil, err
	}
	for i, captured := range staged {
		// Capture first verifies each physical staged history under the exact
		// authorized lineage. A projected ancestor alone could hide an
		// unexpected physical suffix; also compare its pre-projection marker.
		wantStep, wantRoot := original[i].Head()
		gotStep, gotRoot := captured.Head()
		if !original[i].MatchesPhysicalSource(captured) || gotStep != wantStep || gotRoot != wantRoot {
			return nil, bad("The verified cut differs between the pending bundle and the explicitly selected history")
		}
	}
	return staged, nil
}

func (sel carrySelection) recheckSource(session *timeline.Session, books string, original []*timeline.Committed) error {
	current, err := sel.capture(session, books)
	if err != nil {
		return err
	}
	for i, captured := range current {
		if !original[i].SameSourceCut(captured) {
			return bad("The verified cut of the original history or an ancestor changed during carry; nothing was published")
		}
	}
	return nil
}
