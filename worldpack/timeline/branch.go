package timeline

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

type verifiedView struct {
	cut     cut
	marker  []byte
	raw     []byte
	stone   *chronos.Ledger
	history History
}

// verificationTrace is local to one read, not part of the cached view.
// An action step can be traced through its inheriting links; a requested
// direct parent is captured only by the selected child's verification.
type verificationTrace struct {
	at         int
	ancestor   string
	parentName string
	direct     *History
}

func (s *Session) verifyPath(dir string, visiting map[string]bool) (view verifiedView, err error) {
	return s.verifyPathWithLocks(dir, visiting, false, nil)
}

func (s *Session) verifyPathWithLocks(dir string, visiting map[string]bool, restoreLocks bool, trace *verificationTrace) (verifiedView, error) {
	return s.verifySelectedPath(dir, visiting, restoreLocks, trace, false)
}

func (s *Session) verifySelectedPath(dir string, visiting map[string]bool, restoreLocks bool, trace *verificationTrace, forRun bool) (view verifiedView, err error) {
	r := s.rule
	key, err := pathKey(dir)
	if err != nil {
		return view, err
	}
	if visiting[key] {
		return view, fmt.Errorf("timeline: cycle in branch ancestry at %q", dir)
	}
	visiting[key] = true
	defer delete(visiting, key)
	err = withReader(dir, restoreLocks, func() error {
		c, marker, err := s.loadCutBytes(dir)
		if err != nil {
			return err
		}
		if trace != nil && trace.direct != nil && (c.Fork == nil || c.Fork.Source != trace.parentName) {
			return errors.New("timeline: selected history does not record the named direct parent")
		}
		if err := checkPendingBranch(dir, r, c); err != nil {
			return err
		}
		var raw []byte
		if forRun && c.Pending {
			raw, err = checkedInterruptedPrefix(dir, c, marker)
		} else {
			raw, _, _, err = capture(dir, c, false)
		}
		if err != nil {
			return s.describeDamage(dir, c, raw, visiting, err)
		}
		var reused bool
		view, reused, err = s.verifyCaptured(key, c, marker, raw)
		if err != nil {
			return err
		}
		if err := s.verifyParentOf(dir, view, visiting, restoreLocks, trace); err != nil {
			return err
		}
		if !reused {
			s.remember(key, view)
		}
		return nil
	})
	if err != nil {
		return verifiedView{}, err
	}
	return view, nil
}

// verifyCaptured replays only the supplied bytes. Callers validate the cut
// and handle any ancestry before retaining a new view in the session cache.
func (s *Session) verifyCaptured(key string, c cut, marker, raw []byte) (verifiedView, bool, error) {
	if existing, ok := s.reuse(key, marker, raw); ok {
		return existing, true, nil
	}
	r := s.rule
	if s.replay != nil && r.modern() && !s.legacyV1 && !c.Pending {
		// Each captured book gets its own law from genesis. In particular,
		// a child's inherited records do not borrow the parent's replay.
		r.Advance = s.replay()
	}
	initial, hosted, err := r.prepare()
	if err != nil {
		return verifiedView{}, false, err
	}
	stone, deeds, err := replayJournal(raw, r, hosted)
	if err != nil {
		return verifiedView{}, false, err
	}
	history, switched, err := inspect(deeds, raw, r, c, initial, s.legacyV1)
	if err != nil {
		return verifiedView{}, false, err
	}
	if c.Fork != nil && !switched {
		return verifiedView{}, false, errors.New("timeline: branch change is not yet committed; resume the branch")
	}
	return verifiedView{cut: c, marker: marker, raw: raw, stone: stone, history: history}, false, nil
}

func replayJournal(raw []byte, r Rule, hosted *kernel.HostedRealm) (*chronos.Ledger, []chronos.AionDecree, error) {
	stone, err := chronos.InspectAnchoredJournalBytes(raw)
	if err != nil {
		return nil, nil, err
	}
	fresh := chronos.NewAionLedger(hosted.Realm())
	replay, err := hosted.NewRuntimeOnStone(r.runID(), r.console().self, fresh)
	if err != nil {
		return nil, nil, err
	}
	result, err := stone.Verify(replay, hosted.Realm().GenesisCheckpoint())
	if err != nil {
		return nil, nil, err
	}
	if !result.Verified() {
		return nil, nil, result.Divergence
	}
	deeds := fresh.DeedsFrom(0)
	return stone, deeds, chronos.CheckAionJournalEncoding(raw, deeds)
}

func (s *Session) verifyParentOf(dir string, child verifiedView, visiting map[string]bool, restoreLocks bool, trace *verificationTrace) error {
	fork := child.cut.Fork
	if fork == nil || !s.rule.modern() {
		return nil
	}
	// The verified source boundary includes its step at the fork.
	var inherited *verificationTrace
	if trace != nil && trace.at > 0 && trace.at <= fork.At {
		inherited = trace
	}
	parent, err := s.verifiedParentWithTrace(dir, *fork, visiting, restoreLocks, inherited)
	if err != nil {
		return err
	}
	if err := matchParentDeeds(child, parent, *fork); err != nil {
		return err
	}
	if inherited != nil && inherited.ancestor == "" {
		inherited.ancestor = fork.Source
	}
	if trace != nil && trace.direct != nil {
		*trace.direct = parent.history
	}
	return nil
}

func matchParentDeeds(child, parent verifiedView, fork forkPoint) error {
	// Each view has independently replayed and matched the exact native
	// writer encoding. Equal whole records prove equal deeds without
	// serializing and hashing both inherited histories again.
	prefix, err := prefixAt(parent.raw, fork.SourcePosition)
	if fork.SourcePosition < 1 || err != nil || !bytes.HasPrefix(child.raw, prefix) {
		return fmt.Errorf("timeline: inherited deeds differ from parent %q: verified journal prefixes differ", fork.Source)
	}
	return nil
}

// Branch copies only the verified native prefix, then commits the world's
// change as a new command. The source and destination must be sibling
// directories, and the destination must not already exist.
func Branch(src, dst string, r Rule, at int, change []byte) (h History, err error) {
	return NewSession(r).Branch(src, dst, at, change)
}

func (s *Session) Branch(src, dst string, at int, change []byte) (h History, err error) {
	return s.BranchRun(src, dst, at, at, change, Options{})
}

// BranchRun commits the change and advances to until under the same native
// writer ownership. It avoids reopening and replaying the new cut before the
// first physical step. AfterFork sees the cut before Before or After run.
func (s *Session) BranchRun(src, dst string, at, until int, change []byte, opts Options) (History, error) {
	return s.branchRun(src, dst, at, until, "", "", change, opts)
}

// BranchRunWithExpectedPrefix requires the source's verified prefix at the
// selected cut, not its current head. The same captured prefix is written to
// the child. A mismatch is refused before running the change or reserving dst.
func (s *Session) BranchRunWithExpectedPrefix(src, dst string, at, until int, expectedPrefix string, change []byte, opts Options) (History, error) {
	if expectedPrefix == "" {
		return History{}, errors.New("timeline: expected the exact source prefix at the branch point")
	}
	return s.branchRun(src, dst, at, until, expectedPrefix, "", change, opts)
}

// BranchRunWithExpectedHead also requires the exact source head at capture.
// Once the prefix is captured the parent may advance independently.
func (s *Session) BranchRunWithExpectedHead(src, dst string, at, until int, expectedPrefix, expectedHead string, change []byte, opts Options) (History, error) {
	if expectedPrefix == "" || expectedHead == "" {
		return History{}, errors.New("timeline: branch needs an exact source prefix and head")
	}
	return s.branchRun(src, dst, at, until, expectedPrefix, expectedHead, change, opts)
}

func (s *Session) branchRun(src, dst string, at, until int, expectedPrefix, expectedHead string, change []byte, opts Options) (History, error) {
	src, dst, err := s.branchPaths(src, dst, at, until)
	if err != nil {
		return History{}, err
	}
	prepared, err := s.prepareBranch(src, at, expectedPrefix, expectedHead, change)
	if err != nil {
		return History{}, err
	}
	return s.commitPreparedBranch(src, dst, at, until, prepared, opts)
}

// WithBranchRunFromSeenParent matches a previously seen parent prefix at
// through, even if its head has advanced. It captures the cut and verifies
// the witness before the caller acquires its writer. The supplied commit is
// bound to this capture and can be used once, during withWriter. The proposed
// change does not run until the caller uses that commit under its writer.
func (s *Session) WithBranchRunFromSeenParent(src, dst string, at, until, through int, digest string, change []byte, withWriter func(commit func(Options) (History, error)) error) error {
	if through < at || digest == "" || withWriter == nil {
		return errors.New("timeline: branch needs a seen parent root at or after its cut and a writer callback")
	}
	src, dst, err := s.branchPaths(src, dst, at, until)
	if err != nil {
		return err
	}
	captured, err := s.captureBranch(src, at, "", "", seenParentRoot{through: through, digest: digest}, change)
	if err != nil {
		return err
	}
	var consumed atomic.Bool
	defer consumed.Store(true)
	return withWriter(func(opts Options) (History, error) {
		if !consumed.CompareAndSwap(false, true) {
			return History{}, errors.New("timeline: captured branch commit is no longer available")
		}
		prepared, err := s.changeBranch(at, captured)
		if err != nil {
			return History{}, err
		}
		return s.commitPreparedBranch(src, dst, at, until, prepared, opts)
	})
}

func (s *Session) branchPaths(src, dst string, at, until int) (string, string, error) {
	r := s.rule
	if err := r.check(src, until); err != nil {
		return "", "", err
	}
	if at < 0 || at > until {
		return "", "", errors.New("timeline: select a branch point in 0..until")
	}
	if !r.modern() {
		return "", "", errors.New("timeline: this is a legacy rule; use its native fork command")
	}
	if dst == "" {
		return "", "", errors.New("timeline: choose a valid new history directory")
	}
	src, err := filepath.Abs(src)
	if err != nil {
		return "", "", err
	}
	dst, err = filepath.Abs(dst)
	if err != nil {
		return "", "", err
	}
	if !validName(filepath.Base(src)) || !validName(filepath.Base(dst)) {
		return "", "", errors.New("timeline: choose a valid new history directory")
	}
	sourceDir, err := pathKey(filepath.Dir(src))
	if err != nil {
		return "", "", err
	}
	targetDir, err := pathKey(filepath.Dir(dst))
	if err != nil {
		return "", "", err
	}
	if sourceDir != targetDir {
		return "", "", errors.New("timeline: source and destination histories must have the same parent directory")
	}
	return src, dst, nil
}

func (s *Session) commitPreparedBranch(src, dst string, at, until int, prepared preparedBranch, opts Options) (History, error) {
	r := s.rule
	point := &forkPoint{At: at, Source: filepath.Base(src), SourcePosition: prepared.position, Parent: prepared.root, Change: string(prepared.change)}
	c := cut{Version: branchVersion, Kind: r.Kind, Steps: r.Steps, Step: at, Position: prepared.position,
		Bytes: int64(len(prepared.prefix)), Root: prepared.root, Pending: true, Fork: point, ForkIntent: point.fingerprint()}
	return s.createBranch(dst, c, prepared.prefix, until, opts)
}

// BranchPreview is an in-process view of one verified cut, not a receipt or
// public projection. Before and After are independently owned by the caller.
// Prefix is the exact native root at the cut; ForkAt is the source history's
// own fork boundary (-1 for an unbranched source).
type BranchPreview struct {
	Before, After []byte `json:"-"`
	Prefix        string `json:"-"`
	ForkAt        int    `json:"-"`
}

// PreviewBranch returns the initial state a native branch would have at the
// selected boundary. It takes only the existing verification locks and
// neither selects a destination nor writes any native command.
func (s *Session) PreviewBranch(src string, at int, change []byte) ([]byte, error) {
	prepared, err := s.previewBranch(src, at, change)
	if err != nil {
		return nil, err
	}
	return bytes.Clone(prepared.state), nil
}

// PreviewBranchAt returns the states on both sides of the proposed change
// and the source prefix from the same verified cut. Like PreviewBranch, it
// does not select a destination or record a change.
func (s *Session) PreviewBranchAt(src string, at int, change []byte) (BranchPreview, error) {
	prepared, err := s.previewBranch(src, at, change)
	if err != nil {
		return BranchPreview{}, err
	}
	return BranchPreview{
		Before: bytes.Clone(prepared.before), After: bytes.Clone(prepared.state),
		Prefix: prepared.root, ForkAt: prepared.forkAt,
	}, nil
}

func (s *Session) previewBranch(src string, at int, change []byte) (preparedBranch, error) {
	r := s.rule
	if err := r.check(src, at); err != nil {
		return preparedBranch{}, err
	}
	if !r.modern() {
		return preparedBranch{}, errors.New("timeline: this is a legacy rule; use its native fork command")
	}
	src, err := filepath.Abs(src)
	if err != nil {
		return preparedBranch{}, err
	}
	if !validName(filepath.Base(src)) {
		return preparedBranch{}, errors.New("timeline: invalid source history directory")
	}
	return s.prepareBranch(src, at, "", "", change)
}

type preparedBranch struct {
	position int
	root     string
	prefix   []byte
	change   []byte
	before   []byte
	state    []byte
	forkAt   int
}

func (s *Session) prepareBranch(src string, at int, expectedPrefix, expectedHead string, change []byte) (preparedBranch, error) {
	captured, err := s.captureBranch(src, at, expectedPrefix, expectedHead, seenParentRoot{}, change)
	if err != nil {
		return preparedBranch{}, err
	}
	return s.changeBranch(at, captured)
}

type seenParentRoot struct {
	through int
	digest  string
}

func (s *Session) captureBranch(src string, at int, expectedPrefix, expectedHead string, seen seenParentRoot, change []byte) (preparedBranch, error) {
	r := s.rule
	if err := requireHistoryDir(src); err != nil {
		return preparedBranch{}, err
	}
	change, err := objectOrEmpty(change)
	if err != nil {
		return preparedBranch{}, fmt.Errorf("timeline: branch change: %w", err)
	}
	view, err := s.verifyPath(src, make(map[string]bool))
	if err != nil {
		return preparedBranch{}, fmt.Errorf("timeline: source did not verify: %w", err)
	}
	if expectedHead != "" && view.history.Digest != expectedHead {
		return preparedBranch{}, ErrRootChanged
	}
	if seen.digest != "" {
		if seen.through >= len(view.history.States) {
			return preparedBranch{}, ErrRootChanged
		}
		root, err := view.prefixDigest(seen.through)
		if err != nil {
			return preparedBranch{}, err
		}
		if root != seen.digest {
			return preparedBranch{}, ErrRootChanged
		}
	}
	position, err := view.boundary(at)
	if err != nil {
		return preparedBranch{}, err
	}
	if (position-1)/deedsPerMoment >= r.momentLimit() {
		return preparedBranch{}, errors.New("timeline: no native moment remains for a branch command")
	}
	prefix, err := prefixAt(view.raw, position)
	if err != nil {
		return preparedBranch{}, err
	}
	root := digest(prefix)
	if expectedPrefix != "" && root != expectedPrefix {
		return preparedBranch{}, ErrRootChanged
	}
	return preparedBranch{
		position: position, root: root, prefix: prefix, change: change,
		before: view.history.States[at], forkAt: view.history.ForkAt,
	}, nil
}

func (s *Session) changeBranch(at int, captured preparedBranch) (preparedBranch, error) {
	// Reject invalid changes before claiming a destination. Replay will
	// execute the same deterministic function as a native law.
	changed, err := s.rule.Change(at, bytes.Clone(captured.before), bytes.Clone(captured.change))
	if err != nil {
		return preparedBranch{}, fmt.Errorf("timeline: invalid change at step %d: %w", at, err)
	}
	if err := jsonState(changed); err != nil {
		return preparedBranch{}, err
	}
	captured.state = changed
	return captured, nil
}

func (s *Session) createBranch(dst string, c cut, prefix []byte, until int, opts Options) (h History, err error) {
	if err := newTimelineDirectory(dst); err != nil {
		return h, fmt.Errorf("timeline: cannot reserve new history %q: %w", dst, err)
	}
	if err := syncTimelineAncestors(dst); err != nil {
		return h, err
	}
	err = withWriter(dst, func() error {
		// Run may get ownership between Mkdir and our acquisition. Never
		// replace a history another process created in that window.
		for _, name := range []string{cutName, journalName} {
			if _, err := os.Lstat(filepath.Join(dst, name)); !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("timeline: refusing to replace %s in %q", name, dst)
			}
		}
		if c.Version == branchVersion {
			// The new format can reconstruct this exact prefix from the
			// verified parent if interrupted before publication.
			if err := saveCut(dst, c); err != nil {
				return err
			}
		}
		if err := publishFile(dst, journalName, prefix); err != nil {
			return err
		}
		if c.Version == formatVersion {
			if err := saveCut(dst, c); err != nil {
				return err
			}
		}
		h, err = s.runPrepared(dst, c, until, opts, nil)
		return err
	})
	return h, err
}

func (view verifiedView) boundary(at int) (int, error) {
	if at < 0 || at >= len(view.history.States) {
		return 0, fmt.Errorf("timeline: step %d is not committed (head is step %d)", at, len(view.history.States)-1)
	}
	position := 1 // Genesis.
	for _, event := range view.history.Events {
		if event.Step > at {
			break
		}
		position = event.Position
	}
	return position, nil
}

func (s *Session) verifiedParent(dir string, fork forkPoint, visiting map[string]bool, restoreLocks bool) (verifiedView, error) {
	return s.verifiedParentWithTrace(dir, fork, visiting, restoreLocks, nil)
}

func (s *Session) verifiedParentWithTrace(dir string, fork forkPoint, visiting map[string]bool, restoreLocks bool, trace *verificationTrace) (verifiedView, error) {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return verifiedView{}, err
	}
	parentDir := filepath.Join(filepath.Dir(absolute), fork.Source)
	if err := requireHistoryDir(parentDir); err != nil {
		return verifiedView{}, fmt.Errorf("timeline: cannot open parent %q: %w", fork.Source, err)
	}
	parent, err := s.verifyPathWithLocks(parentDir, visiting, restoreLocks, trace)
	if err != nil {
		return verifiedView{}, fmt.Errorf("timeline: parent %q did not verify: %w", fork.Source, err)
	}
	if err := checkParentBoundary(parent, fork); err != nil {
		return verifiedView{}, err
	}
	return parent, nil
}

func checkParentBoundary(parent verifiedView, fork forkPoint) error {
	position, err := parent.boundary(fork.At)
	if err != nil || position != fork.SourcePosition {
		return fmt.Errorf("timeline: parent %q no longer has the recorded boundary at step %d", fork.Source, fork.At)
	}
	anchor, err := parent.stone.PrefixAnchor(spec.LedgerPosition(position))
	if err != nil || string(anchor.PrefixRoot) != fork.Parent {
		return fmt.Errorf("timeline: parent %q no longer has the recorded prefix at step %d", fork.Source, fork.At)
	}
	return nil
}

func (s *Session) ensureParent(dir string, c cut) error {
	if err := checkPendingBranch(dir, s.rule, c); err != nil {
		return err
	}
	key, err := pathKey(dir)
	if err != nil {
		return err
	}
	parent, err := s.verifiedParent(dir, *c.Fork, map[string]bool{key: true}, true)
	if err != nil {
		return err
	}
	// An interrupted branch creation may have published the recoverable
	// cut marker but not yet published its prefix. Never regenerate over
	// any existing journal, or when a new action was actually committed.
	if c.Pending && c.Position == c.Fork.SourcePosition {
		_, err := os.Lstat(filepath.Join(dir, journalName))
		if errors.Is(err, os.ErrNotExist) {
			raw, err := prefixAt(parent.raw, c.Position)
			if err != nil || int64(len(raw)) != c.Bytes || digest(raw) != c.Root {
				return errors.New("timeline: branch creation cannot recover the recorded prefix")
			}
			return publishFile(dir, journalName, raw)
		}
		return err
	}
	return nil
}

func requireHistoryDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	// A branch link names a sibling history, not an arbitrary path.
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("not a physical history directory")
	}
	return nil
}

func pathKey(path string) (string, error) {
	p, err := filepath.Abs(path)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p, err
}
