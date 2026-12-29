// Package ledger hosts deterministic solar and orbital models in ORIGIN.
package ledger

import "github.com/origin-realm/origin/worldpack/timeline"

// Rule supplies one version of a deterministic model. Initial and Next must
// return UTF-8 JSON. Next is called from the ORIGIN law, with a one-based
// physical step and the state byte-for-byte as returned by the previous call.
type Rule struct {
	Kind    string
	Steps   int
	Initial func() ([]byte, error)
	Next    func(step int, prev []byte, cno bool) ([]byte, error)
}

// History is a committed, verified cut. States includes the initial state at
// index 0. On the original timeline ForkAt is -1 and ForkDigest is empty.
type History struct {
	States     [][]byte
	Digest     string // ORIGIN's exact physical journal prefix root.
	ForkAt     int
	ForkDigest string // Source prefix root at the step where CNO was switched off.
}

const (
	SF3Kind     = timeline.SF3Kind
	EclipseKind = timeline.LegacyEclipseKind
)

// Run creates an original timeline if needed, or resumes an existing timeline
// through the requested physical step. It never rewinds a committed cut.
func Run(dir string, r Rule, until int) (History, error) {
	h, err := timeline.LegacyV1Rule(r).Run(dir, until)
	return legacyHistory(h), err
}

// Verify independently re-executes the admitted ORIGIN laws from genesis,
// checks the exact writer encoding, and never repairs or rewrites the journal.
func Verify(dir string, r Rule) (History, error) {
	h, err := timeline.LegacyV1Rule(r).Verify(dir)
	return legacyHistory(h), err
}

// Fork copies the exact native prefix through at, without modifying the source,
// then inscribes a CNO switch on the new timeline. The destination must not exist.
func Fork(src, dst string, r Rule, at, until int) (History, error) {
	h, err := timeline.LegacyV1Rule(r).Fork(src, dst, at, until)
	return legacyHistory(h), err
}

// Kind identifies the rule to use before taking ownership. The locked
// operation always checks the actual cut again. No cut means a new run.
func Kind(dir string) (string, error) { return timeline.LegacyV1Kind(dir) }

func legacyHistory(h timeline.History) History {
	return History{States: h.States, Digest: h.Digest, ForkAt: h.ForkAt, ForkDigest: h.ForkDigest}
}
