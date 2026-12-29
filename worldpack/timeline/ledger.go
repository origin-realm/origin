// Package timeline commits and branches whole native ORIGIN moments.
package timeline

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"unicode/utf8"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// Each native moment inscribes the clock driver's cause and grant, followed
// by the console command's cause and grant. Genesis stands alone.
const deedsPerMoment = 4

// AdvanceFunc is the model law for one physical step.
type AdvanceFunc = func(step int, previous, input []byte) ([]byte, error)

// Rule supplies one version of a deterministic model. Every state is exact
// UTF-8 JSON, and the functions must replay without any external actions.
type Rule struct {
	Kind    string
	Steps   int
	Initial func() ([]byte, error)
	Next    func(step int, prev []byte, cno bool) ([]byte, error) // Legacy solar/orbit only.
	// Advance and Change are deterministic native laws. Input and change are
	// UTF-8 JSON objects; the empty object is the default request. An Advance
	// error refuses the step without recording it in the timeline.
	Advance AdvanceFunc
	Change  func(at int, prev, change []byte) ([]byte, error)
}

// History is a committed, verified cut. States indexes physical steps, with
// step zero for genesis. An admitted change at a step replaces that step's
// state for the child, without discarding the recorded change from Events.
type History struct {
	States     [][]byte
	Digest     string // ORIGIN's exact physical journal prefix root.
	ForkAt     int
	ForkDigest string // Source prefix root at the branch point.
	Events     []Event

	// Only fork states superseded by another fork at the same physical step.
	supersededForkStates map[int][]byte // Native grant position of the superseded fork.
}

// ForkState returns the state at the fork's native position. The event must
// be a fork from this history. An unsuperseded fork uses the physical step's
// state, as do legacy forks, whose change is represented by the legacy rule.
func (h History) ForkState(event Event) []byte {
	if state, ok := h.supersededForkStates[event.Position]; ok {
		return state
	}
	return h.States[event.Step]
}

// Event identifies a completed action at its native grant position. A fork's
// Digest is the exact source prefix root, not the child's new prefix root.
type Event struct {
	Step, Position int
	Kind           string
	Payload        []byte
	Parent, Digest string
}

// Options runs callbacks at completed boundaries. Before is invoked before
// any native record of the next step is made. After sees a synced commit.
type Options struct {
	Before    func(step int, prev []byte) ([]byte, error)
	After     func(step, position int, state []byte) error
	AfterFork func(event Event, state []byte) error
}

func (r Rule) modern() bool { return r.Advance != nil }

func (r Rule) check(dir string, until int) error {
	validRule := r.modern() && r.Change != nil && validName(r.Kind) && r.Next == nil && !r.stellar() && r.Kind != "orbit" ||
		!r.modern() && r.Change == nil && (r.stellar() || r.Kind == "orbit") && r.Next != nil
	if dir == "" || !validRule || r.Initial == nil ||
		r.Steps < 1 || r.Steps > (math.MaxInt-1)/deedsPerMoment-branchMoments || until < 0 || until > r.Steps {
		return errors.New("timeline: expected a directory, a compatible rule, and a step in 0..Steps")
	}
	return nil
}

func (r Rule) prepare() ([]byte, *kernel.HostedRealm, error) {
	initial, err := r.Initial()
	if err != nil {
		return nil, nil, fmt.Errorf("timeline: model genesis: %w", err)
	}
	if err := jsonState(initial); err != nil {
		return nil, nil, err
	}
	hosted, err := summon(r, initial)
	return bytes.Clone(initial), hosted, err
}

// Run creates an original timeline if needed, or resumes an existing timeline
// through the requested physical step. It never rewinds a committed cut.
func Run(dir string, r Rule, until int) (h History, err error) {
	return RunWith(dir, r, until, Options{})
}

// RunWith creates or resumes a timeline and publishes each committed step.
func RunWith(dir string, r Rule, until int, opts Options) (h History, err error) {
	return NewSession(r).RunWith(dir, until, opts)
}

// ErrRootChanged means the current journal prefix differs from the one
// the caller used to plan its write.
var ErrRootChanged = errors.New("timeline: journal root changed")

func (s *Session) RunWith(dir string, until int, opts Options) (History, error) {
	return s.runWith(dir, until, opts, nil, false)
}

// RunWithExpectedRoot creates or resumes a timeline only if the current cut
// still binds the given physical prefix. An empty expected root denotes an
// unstarted timeline. The comparison and the write share the same writer lock.
func (s *Session) RunWithExpectedRoot(dir string, until int, expectedRoot string, opts Options) (History, error) {
	return s.runWith(dir, until, opts, &expectedRoot, false)
}

// RunWithCheckedRecovery resumes an existing, independently verified modern
// history. It rechecks both the pinned prefix and any pending advance under
// the native writer lock before the ordinary replay and archive path runs.
func (s *Session) RunWithCheckedRecovery(dir string, until int, expectedRoot string, opts Options) (History, error) {
	if !validDigest(expectedRoot) || expectedRoot == digest(nil) || s.legacyV1 || !s.rule.modern() {
		return History{}, errors.New("timeline: checked recovery needs a verified modern history root")
	}
	return s.runWith(dir, until, opts, &expectedRoot, true)
}

func (s *Session) runWith(dir string, until int, opts Options, expectedRoot *string, checkRecovery bool) (h History, err error) {
	var reuse *parkedTimeline
	var reuseSlot **parkedTimeline
	if s.append != nil && s.append.mu.TryLock() {
		defer s.append.mu.Unlock()
		reuse, s.append.parked = s.append.parked, nil
		reuseSlot = &reuse
	}
	r := s.rule
	if err := s.check(dir, until); err != nil {
		return h, err
	}
	if err := makeTimelineDirectories(dir); err != nil {
		return h, err
	}
	err = withWriter(dir, func() error {
		c, marker, err := s.loadCutBytes(dir)
		if errors.Is(err, os.ErrNotExist) {
			if expectedRoot != nil && *expectedRoot != "" {
				return ErrRootChanged
			}
			if _, stat := os.Lstat(filepath.Join(dir, journalName)); !errors.Is(stat, os.ErrNotExist) {
				return fmt.Errorf("solar ledger: refusing to initialize over a journal without %s", cutName)
			}
			if err := syncTimelineAncestors(dir); err != nil {
				return err
			}
			c = cut{Version: r.cutVersion(), Kind: r.Kind, Steps: r.Steps, Root: digest(nil)}
			if err := saveCut(dir, c); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else if expectedRoot != nil {
			want := *expectedRoot
			if want == "" {
				want = digest(nil)
			}
			if c.Root != want {
				return ErrRootChanged
			}
		}
		if r.modern() && c.Step > until {
			return fmt.Errorf("timeline: committed step %d is after requested step %d", c.Step, until)
		}
		if r.modern() && c.Fork != nil {
			if err := s.ensureParent(dir, c); err != nil {
				return err
			}
		}
		if checkRecovery && c.Pending {
			if _, err := checkedInterruptedPrefix(dir, c, marker); err != nil {
				return err
			}
		}
		h, err = s.runPrepared(dir, c, until, opts, reuseSlot)
		return err
	})
	if err == nil && reuseSlot != nil {
		s.append.parked = reuse
	}
	return h, err
}

// Verify independently re-executes the admitted ORIGIN laws from genesis,
// checks the exact writer encoding, and never repairs or rewrites the journal.
func Verify(dir string, r Rule) (h History, err error) {
	return NewSession(r).Verify(dir)
}

// Fork copies the exact native prefix through at, without modifying the source,
// then inscribes a CNO switch on the new timeline. The destination must not exist.
func Fork(src, dst string, r Rule, at, until int) (h History, err error) {
	return NewSession(r).fork(src, dst, at, until)
}

func (s *Session) fork(src, dst string, at, until int) (h History, err error) {
	r := s.rule
	if err := s.check(src, until); err != nil {
		return h, err
	}
	if dst == "" || !r.stellar() || at < 0 || at > until {
		return h, errors.New("solar ledger: a CNO fork needs a new solar destination and a cut in 0..until")
	}
	prefix, position, err := s.forkPrefix(src, at)
	if err != nil {
		return h, err
	}
	root := digest(prefix)
	c := cut{Version: formatVersion, Kind: r.Kind, Steps: r.Steps, Position: position,
		Bytes: int64(len(prefix)), Root: root, Fork: &forkPoint{At: at, Parent: root}}
	return s.createBranch(dst, c, prefix, until, Options{})
}

func (s *Session) forkPrefix(src string, at int) ([]byte, int, error) {
	if s.legacyV1 {
		return s.v1ForkPrefix(src, at)
	}
	view, err := s.verifyPath(src, make(map[string]bool))
	if err != nil {
		return nil, 0, err
	}
	position, err := view.boundary(at)
	if err != nil {
		return nil, 0, err
	}
	if view.cut.Fork != nil && view.cut.Fork.At <= at {
		return nil, 0, errors.New("solar ledger: CNO is already off at that step")
	}
	prefix, err := prefixAt(view.raw, position)
	return prefix, position, err
}

func (s *Session) runPrepared(dir string, c cut, until int, opts Options, reuse **parkedTimeline) (h History, err error) {
	r := s.rule
	var stone *chronos.Ledger
	var runtime *kernel.Runtime
	var hosted *kernel.HostedRealm
	var switched bool
	var completed, discardStep bool
	advanceState := new(writerAdvanceState)
	journal := filepath.Join(dir, journalName)
	if reuse != nil {
		prior := *reuse
		*reuse = nil
		if prior != nil && prior.cut == c {
			stone, err = prior.stone.Reopen(journal)
			if err != nil {
				return h, err
			}
			if stone != nil {
				h, r, advanceState = prior.history, prior.rule, prior.advance
				runtime, hosted = prior.runtime, prior.hosted
			}
		}
	}
	defer func() {
		if s.legacyV1 && err != nil {
			h = History{}
		}
		if stone == nil {
			return
		}
		if reuse != nil && completed && err == nil && r.modern() &&
			!c.Pending && c.Fork == nil && c.ForkIntent == "" {
			evidence := chronos.JournalEvidence{Bytes: c.Bytes, SHA256: spec.Hash(c.Root)}
			parked, parkErr := stone.ParkAnchoredJournal(evidence)
			if parkErr == nil {
				*reuse = &parkedTimeline{
					cut: c, stone: parked, runtime: runtime, hosted: hosted,
					rule: r, advance: advanceState, history: h,
				}
				h = cloneHistory(h)
				return
			}
			err = parkErr
		}
		releaseErr := stone.Release()
		err = errors.Join(err, releaseErr)
		// The timeline owner is still held. Never clear a marker after an
		// ambiguous write or after a failed attempt to release the journal.
		if discardStep && releaseErr == nil {
			err = errors.Join(err, discardPendingStep(dir, c))
		}
	}()
	if stone == nil {
		if r.modern() {
			ordinary := r.Advance
			var continuing AdvanceFunc
			if s.writer != nil {
				continuing = s.writer()
			}
			r.Advance = func(step int, prev, input []byte) ([]byte, error) {
				advance := ordinary
				if advanceState.active && continuing != nil {
					advance = continuing
				}
				state, err := advance(step, prev, input)
				advanceState.refused = err
				return state, err
			}
		}
		var initial []byte
		initial, hosted, err = r.prepare()
		if err != nil {
			return h, err
		}
		raw, tail, exists, err := capture(dir, c, true)
		if err != nil {
			visiting := make(map[string]bool)
			if key, keyErr := pathKey(dir); keyErr == nil {
				visiting[key] = true
			}
			return h, s.describeDamage(dir, c, raw, visiting, err)
		}
		if !s.legacyV1 && tail && c.Position != 0 {
			// Keep the file untouched if the supposedly committed prefix does
			// not replay, or if the caller has requested an earlier boundary.
			_, deeds, err := replayJournal(raw, r, hosted)
			if err != nil {
				return h, err
			}
			head, _, err := inspectHead(deeds, raw, r, c)
			if err != nil {
				return h, err
			}
			if head > until {
				return h, fmt.Errorf("timeline: committed step %d is after requested step %d", head, until)
			}
		}
		if s.legacyV1 && tail && c.Position != 0 {
			// The original writer trusted only the cut's authenticated bytes.
			// It discarded the tail before reopening, without rerunning Next.
			if err := truncateJournal(journal, c.Bytes); err != nil {
				return h, err
			}
		} else if !s.legacyV1 && tail {
			if err := archivePendingTail(dir, c, raw); err != nil {
				return h, fmt.Errorf("timeline: step %d: %w", c.Step, err)
			}
		}
		if exists && c.Position == 0 {
			// Only the empty stone is removed. A fresh anchored stone needs a
			// new file; any previous bytes are already in the recovery archive.
			if err := os.Remove(journal); err != nil {
				return h, err
			}
			exists = false
		}
		stone, err = chronos.OpenAnchoredAionJournal(journal, hosted.Realm(), !exists)
		if err != nil {
			return h, err
		}
		if c.Position == 0 {
			runtime, err = hosted.NewRuntimeOnStone(r.runID(), r.console().self, stone)
			if err != nil {
				return h, err
			}
			if err := commitCut(dir, stone, &c, 0, func() error { _, err := runtime.Begin(); return err }); err != nil {
				return h, err
			}
			h = History{States: [][]byte{initial}, Digest: c.Root, ForkAt: -1}
		} else {
			deeds := stone.DeedsFrom(0)
			if err := chronos.CheckAionJournalEncoding(raw, deeds); err != nil {
				return h, err
			}
			h, switched, err = inspect(deeds, raw, r, c, initial, s.legacyV1)
			if err != nil {
				return h, err
			}
			if len(h.States)-1 > until {
				return h, fmt.Errorf("solar ledger: committed step %d is after requested step %d", len(h.States)-1, until)
			}
			// Remount only the writer's own verified replay. The recovery
			// preflight above must not seed it or advance its memory.
			advanceState.active = true
			runtime, err = hosted.ResumeRuntime(r.runID(), r.console().self, stone)
			advanceState.active = false
			if err != nil {
				return h, err
			}
		}
	}
	if c.Fork != nil && !switched {
		var state []byte
		err := commitCut(dir, stone, &c, c.Step, func() error {
			var err error
			state, err = adjudicate(runtime, r, c.Position, c.Fork, nil, s.legacyV1)
			return err
		})
		if err != nil {
			return History{}, err
		}
		event := forkEvent(*c.Fork, c.Position)
		h.appendFork(event, state, r.modern())
		h.Digest = c.Root
		if opts.AfterFork != nil {
			event.Payload = bytes.Clone(event.Payload)
			if err := opts.AfterFork(event, bytes.Clone(state)); err != nil {
				return h, err
			}
		}
	}
	// The standalone writer keeps a pending marker until the retried step
	// commits, unless the caller only asked to resume the current boundary.
	if c.Pending && (!s.legacyV1 || len(h.States)-1 == until) {
		c.Pending = false
		if err := saveCut(dir, c); err != nil {
			return h, err
		}
	}
	for len(h.States)-1 < until {
		step := len(h.States)
		var input []byte
		if opts.Before != nil {
			input, err = opts.Before(step, bytes.Clone(h.States[step-1]))
			if err != nil {
				return h, err
			}
		}
		if r.modern() {
			input, err = objectOrEmpty(input)
			if err != nil {
				return h, fmt.Errorf("timeline: step %d input: %w", step, err)
			}
		} else if len(input) != 0 && !bytes.Equal(input, []byte("{}")) {
			return h, errors.New("timeline: the legacy model does not admit step input")
		}
		var state []byte
		err := commitCut(dir, stone, &c, step, func() error {
			advanceState.refused = nil
			var err error
			advanceState.active = true
			state, err = adjudicate(runtime, r, c.Position, nil, input, s.legacyV1)
			// Any independent restaging for the size diagnostic uses the
			// ordinary law, not the possibly already advanced writer.
			advanceState.active = false
			if advanceState.refused != nil && errors.Is(err, genesis.ErrLawImplementation) {
				discardStep = true
				return fmt.Errorf("timeline: step %d refused: %w", step, advanceState.refused)
			}
			if r.modern() && stepRecordTooLarge(err, c.Position, stone, r, hosted) {
				discardStep = true
				return fmt.Errorf("timeline: step %d is too large: each encoded journal record may be at most %d bytes (4 MiB)", step, chronos.VERSE_LIMIT_BYTES)
			}
			return err
		})
		if err != nil {
			return History{}, err
		}
		h.States = append(h.States, state)
		h.Events = append(h.Events, Event{Step: step, Position: c.Position, Kind: "step", Payload: stepInput(r, input), Digest: c.Root})
		h.Digest = c.Root
		if opts.After != nil {
			if err := opts.After(step, c.Position, bytes.Clone(state)); err != nil {
				return h, err
			}
		}
	}
	h.Digest = c.Root
	completed = true
	return h, nil
}

// commitCut publishes the boundary only after the native inscriptions have
// synced. A dying process can leave a cause, a torn verse, or an entire
// unacknowledged moment: no such suffix is a committed physical step.
func commitCut(dir string, stone *chronos.Ledger, c *cut, step int, inscribe func() error) error {
	if !c.Pending {
		c.Pending = true
		if err := saveCut(dir, *c); err != nil {
			return err
		}
	}
	if err := inscribe(); err != nil {
		return err
	}
	position := stone.DeedCount()
	anchor, err := stone.PrefixAnchor(spec.LedgerPosition(position))
	if err != nil {
		return err
	}
	info, err := os.Stat(filepath.Join(dir, journalName))
	if err != nil {
		return err
	}
	c.Position, c.Bytes, c.Root, c.Pending = position, info.Size(), string(anchor.PrefixRoot), false
	if c.Version == branchVersion {
		c.Step = step
	}
	return saveCut(dir, *c)
}

func prayer(r Rule, moment spec.WorldMoment, fork *forkPoint, input []byte) spec.Prayer {
	verb, payload := stepVerb, json.RawMessage(`{}`)
	switch {
	case r.modern() && fork != nil:
		verb = changeVerb
		payload, _ = json.Marshal(fork)
	case r.modern():
		payload, _ = json.Marshal(modelInput{Input: string(input)})
	case fork != nil:
		verb = forkVerb
		payload = json.RawMessage(`{"parent":"` + fork.Parent + `"}`)
	}
	console := r.console()
	return spec.Prayer{IntentID: spec.PrayerID(fmt.Sprintf("%s-%d", verb, moment)), RunID: r.runID(),
		Origin: spec.OriginResidentWill, VerbID: spec.VerbID(verb), RequestedAt: moment,
		SelfID: &console.self, IncarnationID: &console.life, MindEpochID: &console.epoch,
		Targets: []string{}, CausalParents: []spec.EventID{}, Payload: payload}
}

func adjudicate(runtime *kernel.Runtime, r Rule, position int, fork *forkPoint, input []byte, exactPayload bool) ([]byte, error) {
	moment := spec.WorldMoment((position - 1) / deedsPerMoment)
	request := prayer(r, moment, fork, input)
	deeds, err := runtime.ProcessMoment(moment, []spec.Prayer{request})
	if err != nil {
		return nil, err
	}
	if len(deeds) != deedsPerMoment {
		return nil, fmt.Errorf("timeline: native moment %d wrote %d deeds, want %d", moment, len(deeds), deedsPerMoment)
	}
	return stateFromMoment(deeds, request, exactPayload)
}

func isObject(raw []byte) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{' && utf8.Valid(raw) && json.Valid(raw)
}

func objectOrEmpty(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return []byte("{}"), nil
	}
	if !isObject(raw) {
		return nil, errors.New("expected a UTF-8 JSON object")
	}
	return bytes.Clone(raw), nil
}

func stepInput(r Rule, input []byte) []byte {
	if !r.modern() {
		return []byte("{}")
	}
	return bytes.Clone(input)
}

func forkEvent(fork forkPoint, position int) Event {
	return Event{Step: fork.At, Position: position, Kind: "fork", Payload: []byte(fork.Change), Parent: fork.Source, Digest: fork.Parent}
}

func (h *History) appendFork(event Event, state []byte, modern bool) {
	if modern {
		if n := len(h.Events); n > 0 {
			previous := h.Events[n-1]
			if previous.Kind == "fork" && previous.Step == event.Step {
				if h.supersededForkStates == nil {
					h.supersededForkStates = make(map[int][]byte)
				}
				h.supersededForkStates[previous.Position] = h.States[event.Step]
			}
		}
		h.States[event.Step] = state
	}
	h.Events = append(h.Events, event)
}

func inspect(deeds []chronos.AionDecree, raw []byte, r Rule, c cut, initial []byte, exactPayload bool) (History, bool, error) {
	h := History{States: [][]byte{initial}, Digest: c.Root, ForkAt: -1}
	_, committed, err := inspectJournal(deeds, raw, r, c, exactPayload, &h)
	if err != nil {
		return History{}, false, err
	}
	return h, committed, nil
}

func inspectHead(deeds []chronos.AionDecree, raw []byte, r Rule, c cut) (step int, forkCommitted bool, err error) {
	return inspectJournal(deeds, raw, r, c, false, nil)
}

// inspectJournal validates the entire cut. A non-nil history additionally
// collects the states and events needed by the caller after validation.
func inspectJournal(deeds []chronos.AionDecree, raw []byte, r Rule, c cut, exactPayload bool, history *History) (step int, forkCommitted bool, err error) {
	if len(deeds) != c.Position || len(deeds) == 0 || (len(deeds)-1)%deedsPerMoment != 0 || deeds[0].Event.Type != "administration.genesis" {
		return 0, false, errors.New("timeline: expected genesis and whole native moments through the committed cut")
	}
	var finalFork *forkPoint
	if c.Fork != nil {
		position := c.Fork.SourcePosition
		if !r.modern() {
			position = 1 + deedsPerMoment*c.Fork.At
		}
		prefix, err := prefixAt(raw, position)
		if err != nil || digest(prefix) != c.Fork.Parent {
			return 0, false, errors.New("timeline: fork proof differs from the inherited prefix")
		}
		if history != nil {
			history.ForkAt, history.ForkDigest = c.Fork.At, c.Fork.Parent
		}
	}
	// A change proves the raw prefix before its own moment. A full history
	// also needs each step's digest. Hash only when one of those needs it,
	// and extend from the last such boundary rather than hashing it again.
	var prefixHash hash.Hash
	hashed := 0
	prefixDigest := func(end int) string {
		if prefixHash == nil {
			prefixHash = sha256.New()
		}
		prefixHash.Write(raw[hashed:end])
		hashed = end
		return fmt.Sprintf("sha256:%x", prefixHash.Sum(nil))
	}
	genesis, err := prefixAt(raw, 1)
	if err != nil {
		return 0, false, err
	}
	consumed := len(genesis)
	physicalStep := 0
	for i := 1; i < len(deeds); i += deedsPerMoment {
		var fork *forkPoint
		var input []byte
		moment := spec.WorldMoment((i - 1) / deedsPerMoment)
		result, err := readMoment(deeds[i:i+deedsPerMoment], moment)
		if err != nil {
			return 0, false, err
		}
		if r.modern() {
			switch result.Prayer.VerbID {
			case changeVerb:
				var actual forkPoint
				if err := json.Unmarshal(result.Prayer.Payload, &actual); err != nil || !actual.valid(r.Steps) ||
					actual.At != physicalStep || actual.SourcePosition != i || actual.Parent != prefixDigest(consumed) {
					return 0, false, fmt.Errorf("timeline: invalid inherited prefix proof at position %d", i)
				}
				fork, finalFork = &actual, &actual
			case stepVerb:
				var argument modelInput
				if err := json.Unmarshal(result.Prayer.Payload, &argument); err != nil || !isObject([]byte(argument.Input)) {
					return 0, false, fmt.Errorf("timeline: invalid input at position %d", i+deedsPerMoment)
				}
				input = []byte(argument.Input)
			default:
				return 0, false, fmt.Errorf("timeline: unknown command at position %d", i+deedsPerMoment)
			}
		} else if c.Fork != nil && finalFork == nil && physicalStep == c.Fork.At {
			fork, finalFork = c.Fork, c.Fork
		}
		request := prayer(r, moment, fork, input)
		state, err := stateFromGrant(result, request, exactPayload)
		if err != nil {
			return 0, false, err
		}
		piece, err := prefixAt(raw[consumed:], deedsPerMoment)
		if err != nil {
			return 0, false, err
		}
		consumed += len(piece)
		position := i + deedsPerMoment
		if fork != nil {
			if history != nil {
				history.appendFork(forkEvent(*fork, position), state, r.modern())
			}
		} else {
			physicalStep++
			if history != nil {
				history.States = append(history.States, state)
				history.Events = append(history.Events, Event{
					Step: physicalStep, Position: position, Kind: "step",
					Payload: stepInput(r, input), Digest: prefixDigest(consumed),
				})
			}
		}
	}
	if physicalStep > r.Steps || consumed != len(raw) {
		return 0, false, errors.New("timeline: invalid committed physical steps or trailing bytes")
	}
	committed := finalFork != nil
	if r.modern() {
		if physicalStep != c.Step {
			return 0, false, errors.New("timeline: step marker differs from recorded steps")
		}
		switch {
		case c.Fork == nil:
			if finalFork != nil {
				return 0, false, errors.New("timeline: branch marker is missing")
			}
		case c.Position == c.Fork.SourcePosition:
			// Branch prefix was copied, but its command was not committed.
			committed = false
		case finalFork == nil || *finalFork != *c.Fork:
			return 0, false, errors.New("timeline: branch marker differs from the native command")
		}
	}
	return physicalStep, committed, nil
}

type momentGrant struct {
	Law    string `json:"law_id"`
	Prayer spec.Prayer
	Writes map[string]json.RawMessage
}

func readMoment(deeds []chronos.AionDecree, moment spec.WorldMoment) (momentGrant, error) {
	var grant momentGrant
	clock, tick, cause, decision := deeds[0], deeds[1], deeds[2], deeds[3]
	if clock.Event.Type != "prayer.world-driver" || tick.Event.Type != "granted" || tick.Cause != clock.Event.EventID ||
		clock.Event.WorldTime != moment || tick.Event.WorldTime != moment ||
		cause.Event.Type != "prayer.resident-will" || decision.Event.Type != "granted" || decision.Cause != cause.Event.EventID ||
		cause.Event.WorldTime != moment || decision.Event.WorldTime != moment {
		return grant, fmt.Errorf("timeline: incomplete or refused native moment %d", moment)
	}
	err := json.Unmarshal(decision.Event.Payload, &grant)
	return grant, err
}

func stateFromMoment(deeds []chronos.AionDecree, request spec.Prayer, exactPayload bool) ([]byte, error) {
	result, err := readMoment(deeds, request.RequestedAt)
	if err != nil {
		return nil, err
	}
	return stateFromGrant(result, request, exactPayload)
}

func stateFromGrant(result momentGrant, request spec.Prayer, exactPayload bool) ([]byte, error) {
	payloadMatches := bytes.Equal(result.Prayer.Payload, request.Payload)
	if !payloadMatches && !exactPayload {
		payloadMatches = samePayload(result.Prayer.Payload, request.Payload)
	}
	if result.Prayer.IntentID != request.IntentID || result.Prayer.RunID != request.RunID ||
		result.Prayer.VerbID != request.VerbID || result.Prayer.Origin != request.Origin ||
		!payloadMatches {
		return nil, fmt.Errorf("timeline: unexpected command at native moment %d", request.RequestedAt)
	}
	if request.VerbID == forkVerb {
		if result.Law != forkLaw || string(result.Writes[cnoPath]) != "false" {
			return nil, errors.New("timeline: branch lacks the native CNO disable decision")
		}
		return nil, nil
	}
	law := stepLaw
	if request.VerbID == changeVerb {
		law = changeLaw
	}
	var state string
	if result.Law != law || json.Unmarshal(result.Writes[statePath], &state) != nil {
		return nil, fmt.Errorf("timeline: missing physical state at native moment %d", request.RequestedAt)
	}
	b := []byte(state)
	return b, jsonState(b)
}

func samePayload(actual, expected []byte) bool {
	if bytes.Equal(actual, expected) {
		return true
	}
	// The native runtime may canonically order or escape the outer object.
	// The world's exact input/change stays in a string inside that object.
	var args [2]map[string]any
	for i, raw := range [][]byte{actual, expected} {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if !isObject(raw) || decoder.Decode(&args[i]) != nil {
			return false
		}
	}
	return reflect.DeepEqual(args[0], args[1])
}
