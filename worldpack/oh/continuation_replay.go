package oh

import "github.com/origin-realm/origin/worldpack/timeline"

type materialParentReplay struct {
	dir    string
	verify func() (timeline.History, error)
}

// NextMaterialPage publishes and opens a resident continuation normally, then
// binds the successful page to at most one verified default parent view.
func (l *Ledger) NextMaterialPage(dir string, base Snapshot, setup func(string) error, selected ...string) (Snapshot, error) {
	child, err := l.NextPageWithSetup(dir, base, setup, selected...)
	if err != nil {
		return Snapshot{}, err
	}
	s, err := child.Open()
	if err == nil && setup != nil && s.page != nil && l.defaultContinuationSource() {
		if verify := l.session.BindVerifiedRead(l.dir, s.page.source.ParentDigest); verify != nil {
			s.page.replay = &materialParentReplay{dir: l.dir, verify: verify}
		}
	}
	return s, err
}

// NewMaterialWorkContinuationLedger makes a fresh continuation mount for
// in-process material work. Append must still recheck the child and source.
func NewMaterialWorkContinuationLedger(dir string, base Snapshot) *Ledger {
	l := NewContinuationLedger(dir, NewLedger(base.ParentDir()))
	if base.page != nil && base.dir == dir {
		l.parentReplay = base.page.replay
	}
	return l
}

// CheckMaterialContinuationParent matches the live parent against the page's
// private binding without exposing the parent's current snapshot.
func (s Snapshot) CheckMaterialContinuationParent() (bool, error) {
	if s.page == nil {
		return false, nil
	}
	parent, err := NewLedger(s.ParentDir()).open(s.page.replay)
	if err != nil {
		return false, err
	}
	source := s.page.source
	return parent.Digest == source.ParentDigest && len(parent.Log) == source.ParentSteps, nil
}

func (l *Ledger) defaultContinuationSource() bool {
	return l.parent == nil && l.pageSession == nil && l.session != nil &&
		len(l.checks) == 0 && len(l.materialChecks) == 0
}
