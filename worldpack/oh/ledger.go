package oh

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/origin-realm/origin/worldpack/oh/rules"
	"github.com/origin-realm/origin/worldpack/timeline"
)

type Ledger struct {
	dir            string
	session        *timeline.Session
	legacy         *timeline.Session
	pageSession    *timeline.Session
	parent         *Ledger
	checks         map[Ref]Check
	materialChecks map[Ref]rules.MaterialCheck
	parentReplay   *materialParentReplay
}

// NewLedger opens an Oh ledger. Register deterministic world checks by
// immutable name when sharing the same ledger with a 0x00 world.
func NewLedger(dir string, registry ...map[string]Check) *Ledger {
	checks := make(map[Ref]Check)
	for _, set := range registry {
		for name, check := range set {
			checks[hash([]byte(name))] = check
		}
	}
	return newLedger(dir, checks, nil)
}

func newLedger(dir string, checks map[Ref]Check, materials map[Ref]rules.MaterialCheck) *Ledger {
	return &Ledger{dir: dir, checks: checks, materialChecks: materials,
		session: timeline.NewAppendSession(world(checks, materials, false).Rule()),
		legacy:  timeline.NewSession(world(checks, materials, true).Rule())}
}

type Use struct {
	Task       string `json:"task"`
	Tree       string `json:"tree"`
	Submission Ref    `json:"submission"`
	CheckInput Ref    `json:"checkInput,omitempty"` // Material manifest; Git uses the tree.
}

type Record struct {
	Step      int      `json:"step"`
	Ref       Ref      `json:"ref"`
	Entry     Entry    `json:"entry"`
	Rejection string   `json:"rejection,omitempty"`
	Uses      []Use    `json:"uses,omitempty"`
	Expired   []string `json:"expired,omitempty"`
}

type Snapshot struct {
	Log               []Record
	Digest            string
	historicalRefusal string
	dir               string
	state             state
	data              map[Ref]Entry
	legacy            bool
	authors           submissionAuthors
	rowHistory        map[Ref][]rowVersion
	selectionVolume   Ref
	prefixRoots       []string
	intakeClosed      bool
	page              *continuationPage
}

type rowVersion struct {
	step int
	task *rules.Task
}

type submissionAuthor struct {
	task, actor, family Ref
	commit, tree        string
	manifest            Ref
}

// This index is reconstructed from admitted submissions, not kept in the
// world state. A return to an earlier version does not erase its authors.
type submissionAuthors []submissionAuthor

func (a *submissionAuthors) admit(f facts) {
	author := submissionAuthor{task: f.Task, actor: f.Actor, family: f.Family, commit: f.Commit, tree: f.Tree}
	if f.Tree == "" {
		author.manifest = f.CheckInput
	}
	*a = append(*a, author)
}

func (a submissionAuthors) guarded(f facts, bound bool, board state) facts {
	f.Strict, f.Bound = true, bound
	if f.Action == verifyWork {
		task := board.Tasks[f.Task]
		checked := task != nil && task.MaterialChecker != ""
		for _, author := range a {
			matches := author.tree != "" && author.tree == f.Tree && (bound || author.commit == f.Commit)
			if checked {
				// The original is fixed and the manifest embeds the claim
				// packet. A new packet cannot make a former author independent.
				matches = author.manifest != ""
			} else if f.MaterialSubject != "" {
				matches = author.manifest == f.MaterialSubject
			}
			if author.task == f.Task && matches &&
				(author.actor == f.Actor || author.actor == f.Decider || author.family == f.Family) {
				f.SameTeam = true
				break
			}
		}
	}
	return f
}

// ReviewIndependent tests only authorship. Append also binds the review to a
// live submission and checks its receipt.
func (s Snapshot) ReviewIndependent(e Entry) bool {
	f := entryFactsFor(e, s.state)
	if task := s.state.Tasks[f.Task]; f.Action == verifyWork && task != nil && task.Material != "" {
		// Preflight can be called before the receipt exists. Authorship is
		// determined by the live manifest, not anything the reviewer claims.
		f.MaterialSubject = task.CheckInput
	}
	return !s.authors.guarded(f, true, s.state).SameTeam
}

// ReviewTicket returns the question-bound ticket for a new review, even when
// the submission predates question-bound tickets.
func (s Snapshot) ReviewTicket(task string) Ref {
	if row := s.state.Tasks[hash([]byte(task))]; row != nil {
		return row.ReviewTicket()
	}
	return ""
}

// BlockingWasteRef returns the admitted return that currently blocks this
// task, if any. Identical reason text does not identify a return.
func (s Snapshot) BlockingWasteRef(task string) Ref {
	if row := s.state.Tasks[hash([]byte(task))]; row != nil {
		return row.Blocked
	}
	return ""
}

func (s Snapshot) HistoricalRefusal() string { return s.historicalRefusal }

func (l *Ledger) Open() (Snapshot, error) {
	return l.open(nil)
}

func (l *Ledger) open(replay *materialParentReplay) (Snapshot, error) {
	s, err := l.replay(replay)
	if err != nil {
		if legacy, unstarted := l.unstarted(); unstarted {
			return Snapshot{dir: l.dir, legacy: legacy}, nil
		}
	}
	if err == nil && s.historicalRefusal != "" {
		return Snapshot{}, errors.New(s.historicalRefusal)
	}
	return s, err
}

// unstarted reports a volume whose creation was interrupted before its genesis
// was committed: a clean cut at zero and not one byte of history. The next
// Append starts it over; Replay still refuses it. An interrupted write must
// first go through RecoverInterrupted.
func (l *Ledger) unstarted() (legacy, ok bool) {
	kind, err := l.cutKind()
	if err != nil || l.pageSession != nil || kind == pageWorldID {
		return false, false
	}
	legacy = kind == legacyID
	var cut struct {
		Position int    `json:"position"`
		Bytes    int64  `json:"bytes"`
		Root     string `json:"prefix_root"`
		Pending  bool   `json:"pending"`
	}
	raw, err := os.ReadFile(filepath.Join(l.dir, "cut.json"))
	if err != nil || json.Unmarshal(raw, &cut) != nil || cut.Position != 0 || cut.Bytes != 0 || cut.Pending ||
		cut.Root != "sha256:"+string(BytesDigest(nil)) {
		return false, false
	}
	info, err := os.Lstat(filepath.Join(l.dir, "history.jsonl"))
	return legacy, errors.Is(err, os.ErrNotExist) || err == nil && info.Mode().IsRegular() && info.Size() == 0
}

// RecoverInterrupted lets an online owner reopen an Oh ledger without treating
// a half-written publication as committed. Replay never calls it.
func (l *Ledger) RecoverInterrupted() error {
	kind, err := l.cutKind()
	if err != nil {
		return err
	}
	if kind == pageWorldID {
		return errors.New("continuation recovery requires a verified source binding")
	}
	if l.pageSession != nil {
		return errors.New("explicit source was supplied but this is not a continuation ledger")
	}
	return timeline.RecoverInterrupted(l.dir)
}

// Replay exposes the original record for offline inspection, including the
// first unsafe decision in an old volume if there is one. Open and Append
// refuse to rely on that volume, including its downstream acceptances.
func (l *Ledger) Replay() (Snapshot, error) {
	return l.replay(nil)
}

func (l *Ledger) replay(replay *materialParentReplay) (Snapshot, error) {
	kind, err := l.cutKind()
	if errors.Is(err, os.ErrNotExist) {
		if l.pageSession != nil {
			return Snapshot{}, fmt.Errorf("open continuation ledger: %w", err)
		}
		// Only a directory with no journal AND no cut can be a new ledger.
		for _, name := range []string{"history.jsonl", "cut.json"} {
			if _, stat := os.Lstat(filepath.Join(l.dir, name)); !errors.Is(stat, os.ErrNotExist) {
				return Snapshot{}, fmt.Errorf("ledger is not empty and has no readable cut: %w", err)
			}
		}
		return Snapshot{dir: l.dir}, nil
	}
	if err != nil {
		return Snapshot{}, err
	}
	session, err := l.sessionForKind(kind)
	if err != nil {
		return Snapshot{}, err
	}
	var history timeline.History
	if kind == worldID && replay != nil && replay.dir == l.dir && l.defaultContinuationSource() {
		history, err = replay.verify()
	} else {
		history, err = session.Verify(l.dir)
	}
	if err != nil {
		return Snapshot{}, err
	}
	return l.snapshot(history, kind == legacyID, kind == pageWorldID)
}

func (l *Ledger) sessionForKind(kind string) (*timeline.Session, error) {
	session := l.session
	if kind == pageWorldID {
		if l.parent == nil || l.pageSession == nil {
			return nil, errors.New("continuation ledger requires its explicit source (--parent-volume)")
		}
		session = l.pageSession
	} else if l.pageSession != nil {
		return nil, errors.New("explicit source was supplied but this is not a continuation ledger")
	} else if kind == legacyID {
		session = l.legacy
	}
	return session, nil
}

// The cut selects a known rule, but only native Verify trusts its contents.
func (l *Ledger) cutKind() (string, error) {
	raw, err := os.ReadFile(filepath.Join(l.dir, "cut.json"))
	if err != nil {
		return "", err
	}
	var marker struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(raw, &marker); err != nil {
		return "", fmt.Errorf("ledger cut: %w", err)
	}
	return ledgerKind(marker.Kind)
}

func ledgerKind(kind string) (string, error) {
	switch kind {
	case worldID + "-world":
		return worldID, nil
	case legacyID + "-world":
		return legacyID, nil
	case pageWorldID + "-world":
		return pageWorldID, nil
	default:
		return "", fmt.Errorf("unknown acceptance world %q", kind)
	}
}

// IntakeClosed reports whether new claims for registered rows are refused.
func (s Snapshot) IntakeClosed() bool {
	if len(s.prefixRoots) > 0 && len(s.Log) == len(s.prefixRoots) {
		return s.intakeClosed
	}
	return !s.legacy && s.state.IntakeClosed(len(s.Log))
}

// PrefixDigest returns the verified journal prefix at step, without binding
// it to a filesystem path, so an exact portable copy has the same digest.
func (s Snapshot) PrefixDigest(step int) string {
	if step < 1 || step > len(s.Log) || step > len(s.prefixRoots) {
		return ""
	}
	return s.prefixRoots[step-1]
}

// IntakeClosedAfterClaimReturn applies the existing return rule to a copy
// of the current state. It's a preflight, not authority to write a return.
func (s Snapshot) IntakeClosedAfterClaimReturn(task string) bool {
	if s.legacy || s.IntakeClosed() {
		return true
	}
	row := s.state.Tasks[hash([]byte(task))]
	if row == nil || row.Claim == "" {
		return true
	}
	claim := s.data[row.ClaimEntry].Claim
	if claim == nil {
		return true
	}
	board := s.state
	board.Tasks = make(map[Ref]*rules.Task, len(s.state.Tasks))
	for ref, previous := range s.state.Tasks {
		taskCopy := *previous
		board.Tasks[ref] = &taskCopy
	}
	entry := Entry{Task: task, Waste: &Waste{Claim: row.Claim, By: claim.By, Reason: "return preflight"}}
	if s.page != nil {
		entry.Page = s.page.source.Nonce
	}
	f := entryFactsFor(entry, s.state)
	f.Strict, f.Drain, f.Bound = true, true, true
	step := len(s.Log) + 1
	return board.Apply(step, f, nil, false) != "" || board.IntakeClosed(step)
}

// SelectionAnchor binds a verified journal prefix to this volume's location
// without exposing that location. Zero, missing, or unverified steps have
// no anchor. This does not replace comparing the current head when writing.
func (s Snapshot) SelectionAnchor(step int) Ref {
	if s.selectionVolume == "" || step < 1 || step > len(s.Log) || step > len(s.prefixRoots) {
		return ""
	}
	root := s.prefixRoots[step-1]
	if root == "" {
		return ""
	}
	return BytesDigest([]byte("oh-selection-anchor-v1\x00" + string(s.selectionVolume) + "\x00" + root))
}

// ClaimRefusal is a read-only preflight for a proposed new claim. The eventual
// append must still bind the packet and compare the same ledger head.
func (s Snapshot) ClaimRefusal(task string, by Actor) string {
	if s.legacy {
		return "unsupported-legacy-entry"
	}
	if s.IntakeClosed() {
		return "volume-intake-closed"
	}
	return s.state.ClaimRefusal(hash([]byte(task)), identity(by.Family))
}

func (s Snapshot) Sealed() bool { return !s.legacy && s.state.Sealed(len(s.Log)) }

// ScopeObservations omits rows already invalidated by an earlier observation
// in this batch. It changes neither the snapshot nor the durable journal.
func (s Snapshot) ScopeObservations(entries []Entry) []Entry {
	if len(entries) == 0 {
		return nil
	}
	board := s.state
	board.Tasks = make(map[Ref]*rules.Task, len(s.state.Tasks))
	for ref, task := range s.state.Tasks {
		row := *task
		board.Tasks[ref] = &row
	}
	observed := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if e.Waste != nil && e.Waste.Scope != "" &&
			board.Apply(len(s.Log)+len(observed)+1, entryFacts(e), nil, s.legacy) == "" {
			observed = append(observed, e)
		}
	}
	return observed
}

// Next opens a new, explicitly named volume without editing the old one.
func (l *Ledger) Next(dir string) (*Ledger, error) {
	s, err := l.Open()
	if err != nil {
		return nil, err
	}
	if s.page != nil {
		return nil, errors.New("a continuation ledger cannot start a later generation")
	}
	if !s.Sealed() {
		return nil, fmt.Errorf("current volume still accepts work or has unfinished work")
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	return newLedger(dir, l.checks, l.materialChecks), nil
}

// ErrLedgerChanged means the history used to plan an append is no longer current.
var ErrLedgerChanged = errors.New("ledger changed since it was opened")

// Append writes a batch in one native write session. Already committed
// steps remain durable if a later one fails; reopen before choosing to retry.
func (l *Ledger) Append(base Snapshot, entries ...Entry) (Snapshot, error) {
	if base.dir != l.dir {
		return Snapshot{}, fmt.Errorf("open this ledger before appending")
	}
	if base.historicalRefusal != "" {
		return Snapshot{}, errors.New(base.historicalRefusal)
	}
	if base.page != nil || l.pageSession != nil {
		// A valid child root alone is not authority after the source changes.
		current, err := l.Open()
		if err != nil {
			return Snapshot{}, err
		}
		if current.Digest != base.Digest || len(current.Log) != len(base.Log) {
			return Snapshot{}, ErrLedgerChanged
		}
		base = current
	}
	for _, entry := range entries {
		if entry.Continuation != nil || entry.Page != "" && (base.page == nil || entry.Page != base.page.source.Nonce) {
			return Snapshot{}, errors.New("entry cannot supply a new or different continuation page")
		}
	}
	return l.append(base, entries)
}

func (l *Ledger) append(base Snapshot, entries []Entry) (Snapshot, error) {
	if len(entries) == 0 {
		return base, nil
	}
	start, end := len(base.Log), len(base.Log)+len(entries)
	session, limit := l.session, MaxEntries
	if base.legacy {
		session, limit = l.legacy, legacySteps
	} else if base.page != nil {
		session = l.pageSession
	}
	if end > limit {
		return Snapshot{}, fmt.Errorf("ledger allows at most %d entries", limit)
	}
	if base.legacy {
		for i, entry := range entries {
			if entry.Claim != nil || entry.Release != nil || entryFacts(entry).Claim != "" {
				return Snapshot{}, fmt.Errorf("entry %d: lead and release require a new volume", start+i+1)
			}
		}
	}
	authors := append(submissionAuthors(nil), base.authors...)
	var f facts
	written := 0
	h, err := session.RunWithExpectedRoot(l.dir, end, base.Digest, timeline.Options{
		Before: func(step int, prev []byte) ([]byte, error) {
			if step != start+written+1 {
				return nil, ErrLedgerChanged
			}
			entry := entries[written]
			if base.page != nil {
				entry.Page = base.page.source.Nonce
			}
			var actual state
			if err := json.Unmarshal(prev, &actual); err != nil {
				return nil, err
			}
			f = authors.guarded(entryFactsFor(entry, actual), true, actual)
			f.Drain = !base.legacy
			if base.page != nil && step == 1 {
				base.page.seedFacts(&f)
			}
			if written == 0 && actual.Last != base.state.Last {
				return nil, ErrLedgerChanged
			}
			if !base.legacy && actual.MustSettle(step) {
				if reason := actual.Apply(step, f, l.checks, false, l.materialChecks); reason != "" {
					return nil, fmt.Errorf("step %d: %s (remaining steps reserved for closing work)", step, reason)
				}
			}
			if err := l.store(f.Ref, entry); err != nil {
				return nil, err
			}
			return json.Marshal(f)
		},
		After: func(_, _ int, settled []byte) error {
			written++
			if f.Action == submitWork {
				var result struct{ Rejection string }
				if err := json.Unmarshal(settled, &result); err != nil {
					return err
				}
				if result.Rejection == "" {
					authors.admit(f)
				}
			}
			return nil
		},
	})
	if err != nil {
		if errors.Is(err, timeline.ErrRootChanged) {
			err = fmt.Errorf("%w: %w", ErrLedgerChanged, err)
		}
		return Snapshot{}, fmt.Errorf("appended %d of %d entries: %w", written, len(entries), err)
	}
	if written != len(entries) {
		return Snapshot{}, fmt.Errorf("%w: wrote %d of %d entries", ErrLedgerChanged, written, len(entries))
	}
	return l.snapshot(h, base.legacy, base.page != nil)
}

func (l *Ledger) snapshot(h timeline.History, legacy, page bool) (Snapshot, error) {
	return l.snapshotWith(h, legacy, page, l.load, nil, false)
}

// snapshotStateDecoder owns the last decoded state and a private copy of
// its bytes when rejected. snapshotWith only reads rejected states, so a
// byte-identical subsequent rejection can use that same decoded state.
type snapshotStateDecoder struct {
	previous    state
	rejectedRaw []byte
}

func (d *snapshotStateDecoder) decode(step int, raw []byte) (state, error) {
	if step > 1 && d.previous.Rejection != "" && len(d.rejectedRaw) != 0 && bytes.Equal(d.rejectedRaw, raw) {
		return d.previous, nil
	}
	var current state
	if err := json.Unmarshal(raw, &current); err != nil {
		return state{}, fmt.Errorf("step %d: %w", step, err)
	}
	d.previous = current
	if current.Rejection != "" {
		// The loader for a later step must not be able to change our
		// record of the bytes that produced d.previous.
		d.rejectedRaw = append(d.rejectedRaw[:0], raw...)
	} else {
		d.rejectedRaw = nil
	}
	return current, nil
}

func (l *Ledger) snapshotWith(h timeline.History, legacy, page bool, load func(Ref) (Entry, error), parent *Snapshot, exactFacts bool) (Snapshot, error) {
	s := Snapshot{dir: l.dir, Digest: h.Digest, data: make(map[Ref]Entry), legacy: legacy,
		rowHistory: make(map[Ref][]rowVersion), prefixRoots: make([]string, 0, len(h.Events))}
	if dir, err := filepath.Abs(l.dir); err == nil {
		s.selectionVolume = BytesDigest([]byte("oh-selection-volume-v1\x00" + dir))
	}
	var decoder snapshotStateDecoder
	strict, drain, guardPass, bound := false, false, false, false
	for _, event := range h.Events {
		previous := decoder.previous
		if event.Kind != "step" || event.Step != len(s.Log)+1 || event.Step >= len(h.States) {
			return Snapshot{}, fmt.Errorf("unexpected acceptance event at step %d", event.Step)
		}
		var f facts
		if err := json.Unmarshal(event.Payload, &f); err != nil {
			return Snapshot{}, fmt.Errorf("step %d: %w", event.Step, err)
		}
		if exactFacts {
			canonical, err := json.Marshal(f)
			if err != nil || !bytes.Equal(canonical, event.Payload) {
				return Snapshot{}, fmt.Errorf("step %d: journal input is not in the Oh writer encoding", event.Step)
			}
		}
		entry, err := load(f.Ref)
		if err != nil {
			return Snapshot{}, fmt.Errorf("step %d: %w", event.Step, err)
		}
		if page && event.Step == 1 {
			if entry.Continuation == nil {
				return Snapshot{}, errors.New("continuation journal is missing its genesis")
			}
			verifiedParent := parent
			if verifiedParent == nil {
				replayed, err := openPageSource(l.parent, l.parentReplay)
				if err != nil {
					return Snapshot{}, err
				}
				verifiedParent = &replayed
			}
			s.page, err = projectPage(*entry.Continuation, *verifiedParent)
			if err != nil {
				return Snapshot{}, err
			}
			if parent == nil {
				s.page.replay = l.parentReplay
			}
			s.authors = append(submissionAuthors(nil), verifiedParent.authors...)
		}
		if page && entry.Page != s.page.source.Nonce {
			return Snapshot{}, fmt.Errorf("step %d: entry belongs to a different continuation page", event.Step)
		}
		// The original v1/v2 prefix retains its original decisions. Once the
		// new rule is used, independently check its authorship facts and do
		// not allow later entries to return to the old rule.
		strict = strict || f.Strict
		drain = drain || f.Drain
		// Older unclaimed reports did not carry this guard. Replay their
		// original decisions, but never drop it once a new report uses it.
		guardPass = guardPass || f.GuardPass
		// A new fact opts in without changing the meaning of stored receipts.
		bound = bound || f.Bound
		expected := entryFactsFor(entry, previous)
		if page && event.Step == 1 {
			s.page.seedFacts(&expected)
		}
		if !guardPass {
			expected.GuardPass = false
		}
		guarded := s.authors.guarded(expected, bound, previous)
		if strict {
			expected = guarded
		}
		expected.Drain = drain
		if drain && (legacy || event.Step > MaxEntries) {
			return Snapshot{}, fmt.Errorf("step %d: outside current volume limits", event.Step)
		}
		if Digest(expected) != Digest(f) {
			return Snapshot{}, fmt.Errorf("step %d: journal and material %s disagree", event.Step, f.Ref)
		}
		current, err := decoder.decode(event.Step, h.States[event.Step])
		if err != nil {
			return Snapshot{}, err
		}
		record := Record{Step: event.Step, Ref: f.Ref, Entry: entry, Rejection: current.Rejection}
		if page && event.Step <= len(s.page.questions)+1 && record.Rejection != "" {
			return Snapshot{}, fmt.Errorf("step %d: invalid continuation genesis or question: %s", event.Step, record.Rejection)
		}
		if drain && record.Rejection != "" && previous.MustSettle(event.Step) {
			return Snapshot{}, fmt.Errorf("step %d: rejection used steps reserved for closing work", event.Step)
		}
		if record.Rejection == "" {
			if !strict && s.historicalRefusal == "" {
				switch {
				case guarded.SameTeam && previous.Tasks[f.Task].Checker == "":
					s.historicalRefusal = fmt.Sprintf("old volume: step %d accepted a review by the submitting team", event.Step)
				case f.Action == wasteWork && f.Scope == "" && f.Claim == "" && previous.Release != "":
					s.historicalRefusal = fmt.Sprintf("old volume: step %d accepted a blocked report without a live claim", event.Step)
				}
			}
			if f.Action == submitWork {
				s.authors.admit(f)
				for _, upstream := range current.Tasks[f.Task].Needs {
					if page {
						if use, inherited := s.page.inherited[upstream]; inherited {
							record.Uses = append(record.Uses, use)
							continue
						}
					}
					task := previous.Tasks[upstream]
					use := Use{Task: s.data[task.Question].Task, Tree: task.Tree, Submission: task.Ticket}
					if task.Material != "" {
						use.CheckInput = task.CheckInput
					}
					record.Uses = append(record.Uses, use)
				}
			}
			for key, row := range current.Tasks {
				previousRow := previous.Tasks[key]
				newExpiry := row.Expired == f.Ref && (previousRow == nil || previousRow.Expired == "")
				if newExpiry {
					record.Expired = append(record.Expired, s.data[row.Question].Task)
				}
				// Other rows change only through dependency invalidation, which
				// can clear a claim without expiring a submission.
				if key == f.Task || newExpiry || (previousRow != nil && previousRow.Claim != row.Claim) {
					s.rowHistory[key] = append(s.rowHistory[key], rowVersion{step: event.Step, task: row})
				}
			}
			sort.Strings(record.Expired)
		}
		s.data[f.Ref] = entry
		s.Log = append(s.Log, record)
		s.prefixRoots = append(s.prefixRoots, event.Digest)
	}
	if page && (s.page == nil || len(s.Log) < len(s.page.questions)+1) {
		return Snapshot{}, errors.New("continuation journal has an incomplete genesis")
	}
	s.state = decoder.previous
	s.intakeClosed = !legacy && s.state.IntakeClosed(len(s.Log))
	return s, nil
}

func (l *Ledger) store(ref Ref, e Entry) error {
	dir := filepath.Join(l.dir, "materials")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	dest := filepath.Join(dir, string(ref))
	if old, err := os.ReadFile(dest); err == nil {
		if hash(old) != ref {
			return fmt.Errorf("material %s is damaged", ref)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".entry-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(raw)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), dest); err != nil {
		if old, readErr := os.ReadFile(dest); readErr != nil || hash(old) != ref {
			return err
		}
	}
	return nil
}

func (l *Ledger) load(ref Ref) (Entry, error) {
	raw, err := os.ReadFile(filepath.Join(l.dir, "materials", string(ref)))
	if err != nil {
		return Entry{}, fmt.Errorf("material %s: %w", ref, err)
	}
	return decodeEntry(ref, raw)
}

func decodeEntry(ref Ref, raw []byte) (Entry, error) {
	var e Entry
	if hash(raw) != ref {
		return e, fmt.Errorf("material %s is damaged", ref)
	}
	err := json.Unmarshal(raw, &e)
	return e, err
}

type Status string

const (
	NotSubmitted Status = "not-submitted"
	Pending      Status = "pending"
	Failed       Status = "failed"
	Passed       Status = "passed"
	Expired      Status = "expired"
	Blocked      Status = "blocked"
)

type Row struct {
	Task       string      `json:"task"`
	Question   Question    `json:"question"`
	Submission *Submission `json:"submission,omitempty"`
	Ticket     Ref         `json:"submissionRef,omitempty"`
	Status     Status      `json:"status"`
	Because    string      `json:"because,omitempty"`
	DecidedBy  string      `json:"decidedBy,omitempty"`
	Reviewer   Actor       `json:"reviewer,omitempty"`
	BeforeRed  bool        `json:"beforeRed"`
	ObservedAt string      `json:"observedAt,omitempty"`
	Claim      *Claim      `json:"claim,omitempty"`
	ClaimRef   Ref         `json:"claimRef,omitempty"`
}

func (s Snapshot) Rows() []Row {
	rows := make([]Row, 0, len(s.state.Tasks))
	for _, task := range s.state.Tasks {
		rows = append(rows, s.row(task))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Task < rows[j].Task })
	return rows
}

// RowAt returns the row after the one-based journal step, including the
// unchanged row after a refusal. A task that does not yet exist has no row.
func (s Snapshot) RowAt(step int, task string) (Row, bool) {
	if step < 1 || step > len(s.Log) {
		return Row{}, false
	}
	versions := s.rowHistory[hash([]byte(task))]
	next := sort.Search(len(versions), func(i int) bool { return versions[i].step > step })
	if next == 0 {
		return Row{}, false
	}
	return s.row(versions[next-1].task), true
}

func (s Snapshot) row(task *rules.Task) Row {
	q := s.data[task.Question]
	row := Row{Task: q.Task, Question: *q.Question, Submission: s.data[task.Submission].Submission,
		Ticket: task.Ticket, Status: NotSubmitted, Claim: s.data[task.ClaimEntry].Claim, ClaimRef: task.Claim}
	if review := s.data[task.Review].Verification; review != nil {
		f := entryFacts(s.data[task.Review])
		row.DecidedBy, row.Reviewer, row.BeforeRed = review.DecidedBy, review.By, task.WasRed(f)
	}
	switch {
	case task.Blocked != "":
		row.Status, row.Because = Blocked, s.data[task.Blocked].Waste.Reason
	case task.Expired != "":
		row.Status = Expired
		cause := s.data[task.Expired]
		row.Because = "dependency changed: " + cause.Task
		if cause.Task == q.Task {
			row.Because = "scope changed"
		}
		if cause.Waste != nil {
			row.ObservedAt = cause.Waste.At
		}
	case task.Passed():
		row.Status = Passed
	case task.Review != "":
		row.Status, row.Because = Failed, failedBecause(row, s.data[task.Review].Verification)
	case task.Submission != "":
		row.Status = Pending
	}
	return row
}

func failedBecause(row Row, review *Verification) string {
	if row.Question.MaterialChecker != "" && review.Proof == nil && !review.Approved {
		return review.Reason
	}
	if review.After.Predicate.ExitCode != 0 {
		return "check failed"
	}
	if !review.Approved {
		return review.Reason
	}
	if !row.BeforeRed {
		return "check did not fail on the baseline"
	}
	return "review did not release this submission"
}
