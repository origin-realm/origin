package oh

import (
	"errors"
	"os"

	"github.com/origin-realm/origin/worldpack/timeline"
)

// InitializeLocalGenesis commits only the native genesis, not an Oh entry.
// The caller creates and explicitly selects an existing empty local directory.
func (l *Ledger) InitializeLocalGenesis() error {
	if err := timeline.CheckPortableDirectory(l.dir); err != nil {
		return err
	}
	files, err := os.ReadDir(l.dir)
	if err != nil {
		return err
	}
	if len(files) != 0 {
		return errors.New("initialization requires an empty local volume")
	}
	_, err = l.session.RunWithExpectedRoot(l.dir, 0, "", timeline.Options{})
	return err
}

// ReplayLocalGenesis verifies this modern, unforked original and its native
// genesis prefix, including a genuine genesis-only cut. Unlike the portable
// copy API, it never prepares any bytes for export.
func (l *Ledger) ReplayLocalGenesis() (Snapshot, string, error) {
	lineage, err := l.session.CaptureLineage(l.dir)
	if err != nil {
		return Snapshot{}, "", err
	}
	committed := lineage[0]
	root, err := committed.PrefixDigest(0)
	if err != nil {
		return Snapshot{}, "", err
	}
	h := committed.History()
	if len(h.Events) == 0 {
		s, err := l.snapshot(h, false, false)
		return s, root, err
	}
	s, _, err := l.readCopyJournal(committed, nil, false)
	return s, root, err
}
