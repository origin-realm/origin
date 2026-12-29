package timeline

import (
	"bytes"
	"errors"
	"sync"

	"github.com/origin-realm/origin/proto/spec"
)

// Session binds one immutable deterministic rule to a bounded verification
// cache. Every use locks and captures the current journal, compares it and its
// cut byte for byte with the replayed view, and revalidates the parent chain.
// A new process or session independently replays the native ledger.
type Session struct {
	rule     Rule
	legacyV1 bool
	mu       sync.Mutex
	use      uint64
	cache    [8]verifiedEntry
	append   *appendMemory
	writer   WriterAdvanceFactory
	replay   ReplayAdvanceFactory
}

type verifiedEntry struct {
	key  string
	use  uint64
	view verifiedView
}

// NewSession freezes rule selection. Its callbacks must retain their
// deterministic semantics over the session lifetime.
func NewSession(rule Rule) *Session { return &Session{rule: rule} }

// WriterAdvanceFactory binds a fresh implementation of the same deterministic
// Advance law for one native writer. It is fed the writer's own verified
// replay, then one live step at a time. It must not retain the previous run or share
// memory with the ordinary law, and it is discarded on any failed write.
type WriterAdvanceFactory func() AdvanceFunc

// ReplayAdvanceFactory binds the same deterministic law for one independent
// replay from genesis. Its projection must derive from its own re-execution,
// not a writer, a recorded result, or a previous replay.
type ReplayAdvanceFactory func() AdvanceFunc

// ScopedLaw projects one authored law into a standalone callback and private
// instances for contiguous writing and (when explicitly offered) cold replay.
type ScopedLaw struct {
	ordinary      AdvanceFunc
	newWriter     WriterAdvanceFactory
	newReplay     ReplayAdvanceFactory
	genesisImport GenesisImport
}

func NewScopedLaw[State any](advance func(*State, int, []byte, []byte) ([]byte, error)) ScopedLaw {
	return ScopedLaw{
		ordinary: func(step int, previous, input []byte) ([]byte, error) {
			return advance(nil, step, previous, input)
		},
		newWriter: func() AdvanceFunc {
			state := new(State)
			return func(step int, previous, input []byte) ([]byte, error) {
				return advance(state, step, previous, input)
			}
		},
	}
}

func (law ScopedLaw) Ordinary() AdvanceFunc               { return law.ordinary }
func (law ScopedLaw) WriterFactory() WriterAdvanceFactory { return law.newWriter }
func (law ScopedLaw) ReplayFactory() ReplayAdvanceFactory { return law.newReplay }

// WithReplay declares a separate cold replay for this authored law. A writer
// declaration alone does not opt the law into scoped verification.
func (law ScopedLaw) WithReplay(replay ReplayAdvanceFactory) ScopedLaw {
	law.newReplay = replay
	return law
}

// NewWriterSession binds an explicitly registered writer implementing rule.
// Verification still uses the ordinary Advance.
func NewWriterSession(rule Rule, writer WriterAdvanceFactory) *Session {
	return NewScopedSession(rule, writer, nil)
}

// NewScopedSession binds the explicitly registered writer and verifier for
// rule. Nil selects the ordinary Advance for that path; neither factory's
// live instance is retained between operations.
func NewScopedSession(rule Rule, writer WriterAdvanceFactory, replay ReplayAdvanceFactory) *Session {
	return &Session{rule: rule, writer: writer, replay: replay}
}

// NewAppendSession also retains the most recent clean, unforked native writer
// between calls. It keeps no ownership between calls and never replaces Verify.
func NewAppendSession(rule Rule) *Session {
	return NewSession(rule).WithParkedWriter()
}

// WithParkedWriter binds the same rule and factories to a fresh session that
// can keep its latest clean, unforked writer without keeping disk ownership.
// The verifier still has its own state and never reuses that writer.
func (s *Session) WithParkedWriter() *Session {
	return &Session{
		rule: s.rule, legacyV1: s.legacyV1, writer: s.writer, replay: s.replay,
		append: &appendMemory{},
	}
}

func (s *Session) Verify(dir string) (History, error) {
	if err := s.check(dir, 0); err != nil {
		return History{}, err
	}
	view, err := s.verifyPath(dir, make(map[string]bool))
	if err != nil {
		return History{}, err
	}
	return cloneHistory(view.history), nil
}

// BindVerifiedRead returns a read-only verifier for an already verified,
// modern unforked cut, if it is still cached for dir. It captures only that
// entry and the original read bindings, never the session or its writer.
func (s *Session) BindVerifiedRead(dir, digest string) func() (History, error) {
	if s.legacyV1 || !s.rule.modern() || digest == "" {
		return nil
	}
	key, err := pathKey(dir)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.cache {
		if entry.key == key && entry.view.history.Digest == digest && entry.view.cut.Fork == nil && !entry.view.cut.Pending {
			rule, replay := s.rule, s.replay
			return func() (History, error) {
				read := Session{rule: rule, replay: replay, use: entry.use, cache: [8]verifiedEntry{entry}}
				return read.Verify(dir)
			}
		}
	}
	return nil
}

// DirectPair is one verified direct edge. ForkAt is the physical step of
// the child's native change, and ForkDigest is the parent's exact inherited
// prefix root there, before the child applied its change.
type DirectPair struct {
	ForkAt     int
	ForkDigest string
	Parent     PairPoint
	Child      PairPoint
}

// PairPoint combines the complete captured head and root of one history
// with its state at the requested physical step, not necessarily at Head.
// State is an independent copy of the native state bytes.
type PairPoint struct {
	Head   int
	Digest string
	State  []byte
}

// VerifyDirectPair verifies a modern child and its exact named direct parent.
// The parent's complete cut is read under the existing shared parent lock
// while the child's shared lock is still held. The same pass verifies all
// ancestry and matches the child's inherited deeds to the parent. Only the
// two requested states are copied out, after the locks have been released.
// It accepts a step from the child's fork through the smaller captured head
// and returns no evidence on error.
func (s *Session) VerifyDirectPair(childDir, parentName string, at int) (DirectPair, error) {
	parent, child, err := s.verifyDirectHistories(childDir, parentName, at)
	if err != nil {
		return DirectPair{}, err
	}
	fork := child.cut.Fork
	parentHead, childHead := len(parent.States)-1, len(child.history.States)-1
	if at < fork.At || at > min(parentHead, childHead) {
		return DirectPair{}, errors.New("timeline: direct pair step must be between the fork and the common head")
	}
	return DirectPair{
		ForkAt:     fork.At,
		ForkDigest: fork.Parent,
		Parent:     PairPoint{Head: parentHead, Digest: parent.Digest, State: bytes.Clone(parent.States[at])},
		Child:      PairPoint{Head: childHead, Digest: child.history.Digest, State: bytes.Clone(child.history.States[at])},
	}, nil
}

func (s *Session) verifyDirectHistories(childDir, parentName string, at int) (History, verifiedView, error) {
	if s.legacyV1 || !s.rule.modern() {
		return History{}, verifiedView{}, errors.New("timeline: direct pair needs a modern native rule")
	}
	if !validName(parentName) {
		return History{}, verifiedView{}, errors.New("timeline: direct pair needs a sibling parent name")
	}
	if err := s.check(childDir, at); err != nil {
		return History{}, verifiedView{}, err
	}
	var parent History
	trace := verificationTrace{parentName: parentName, direct: &parent}
	child, err := s.verifyPathWithLocks(childDir, make(map[string]bool), false, &trace)
	if err != nil {
		return History{}, verifiedView{}, err
	}
	return parent, child, nil
}

// VerifyPrefix returns a copy of the verified history and the native root at
// the requested physical step, including any fork at that boundary. Both
// come from the same captured and verified view.
func (s *Session) VerifyPrefix(dir string, at int) (History, string, error) {
	view, root, err := s.verifiedPrefix(dir, at, nil)
	if err != nil {
		return History{}, "", err
	}
	return cloneHistory(view.history), root, nil
}

// ErrStepNotCommitted means the verified prefix has no requested action step.
var ErrStepNotCommitted = errors.New("timeline: action step is not committed")

// VerifiedStepSource carries a modern native step and its immediately
// preceding state and prefix. Ancestor is the name recorded by the verified
// fork chain, or empty if the step is local to the selected history. A local
// step does not record the directory name under which it was written.
type VerifiedStepSource struct {
	Event        Event
	Previous     []byte
	BeforeDigest string
	Ancestor     string
}

// VerifyStepSource traces one action through the same locked verification as
// VerifyPrefix. It uses only the verified parent cuts, not the fork events
// that happen to survive in the selected history.
func (s *Session) VerifyStepSource(dir string, at int) (VerifiedStepSource, error) {
	if at < 1 || !s.rule.modern() {
		return VerifiedStepSource{}, errors.New("timeline: step source needs a modern rule and a positive action step")
	}
	step := verificationTrace{at: at}
	view, before, err := s.verifiedPrefix(dir, at-1, &step)
	if err != nil {
		return VerifiedStepSource{}, err
	}
	for _, event := range view.history.Events {
		if event.Step == at && event.Kind == "step" {
			event.Payload = bytes.Clone(event.Payload)
			return VerifiedStepSource{
				Event: event, Previous: bytes.Clone(view.history.States[at-1]),
				BeforeDigest: before, Ancestor: step.ancestor,
			}, nil
		}
	}
	return VerifiedStepSource{}, ErrStepNotCommitted
}

func (s *Session) verifiedPrefix(dir string, at int, trace *verificationTrace) (verifiedView, string, error) {
	if err := s.check(dir, at); err != nil {
		return verifiedView{}, "", err
	}
	view, err := s.verifyPathWithLocks(dir, make(map[string]bool), false, trace)
	if err != nil {
		return verifiedView{}, "", err
	}
	root, err := view.prefixDigest(at)
	if err != nil {
		return verifiedView{}, "", err
	}
	return view, root, nil
}

func (view verifiedView) prefixDigest(at int) (string, error) {
	position, err := view.boundary(at)
	if err != nil {
		return "", err
	}
	anchor, err := view.stone.PrefixAnchor(spec.LedgerPosition(position))
	if err != nil {
		return "", err
	}
	return string(anchor.PrefixRoot), nil
}

func (s *Session) reuse(key string, marker, raw []byte) (verifiedView, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.cache {
		entry := &s.cache[i]
		if entry.key == key && bytes.Equal(entry.view.marker, marker) && bytes.Equal(entry.view.raw, raw) {
			s.use++
			entry.use = s.use
			return entry.view, true
		}
	}
	return verifiedView{}, false
}

func (s *Session) remember(key string, view verifiedView) {
	slots, maxRaw := len(s.cache), 4<<20
	// Append sessions revisit larger journals. Use fewer, larger slots
	// without increasing the 32 MiB total budget for raw journal bytes.
	if s.append != nil {
		slots, maxRaw = slots/2, 2*maxRaw
	}
	if len(view.raw) > maxRaw {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	oldest := 0
	for i := range s.cache[:slots] {
		if s.cache[i].key == key {
			oldest = i
			break
		}
		if s.cache[i].use < s.cache[oldest].use {
			oldest = i
		}
	}
	s.use++
	s.cache[oldest] = verifiedEntry{key: key, use: s.use, view: view}
}

func cloneHistory(h History) History {
	states := make([][]byte, len(h.States))
	for i, state := range h.States {
		states[i] = bytes.Clone(state)
	}
	h.States = states
	if h.supersededForkStates != nil {
		states := make(map[int][]byte, len(h.supersededForkStates))
		for position, state := range h.supersededForkStates {
			states[position] = bytes.Clone(state)
		}
		h.supersededForkStates = states
	}
	if h.Events != nil {
		h.Events = append([]Event(nil), h.Events...)
		for i := range h.Events {
			h.Events[i].Payload = bytes.Clone(h.Events[i].Payload)
		}
	}
	return h
}
