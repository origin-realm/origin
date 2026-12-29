package oh

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/origin-realm/origin/worldpack/oh/rules"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// PageSource names the entire source cut and explicitly selected unfinished
// questions. A physical directory name is not authority.
type PageSource struct {
	ParentWorld  string   `json:"parentWorld"`
	ParentDigest string   `json:"parentDigest"`
	ParentSteps  int      `json:"parentSteps"`
	Selected     []string `json:"selected"`
	Nonce        Ref      `json:"nonce"`
}

// NewContinuationLedger binds an existing page to its explicit source.
// Merely supplying a source does not validate it or create a new page.
func NewContinuationLedger(dir string, parent *Ledger) *Ledger {
	l := NewLedger(dir)
	l.parent = parent
	l.pageSession = newContinuationSession()
	return l
}

// BindMaterialContinuation makes a default continuation mount for material work
// using only the matching original ledger's modern verification session.
// It checks the binding, not the current head; callers must still reopen it.
func (l *Ledger) BindMaterialContinuation(dir, parentDir string, base Snapshot) (*Ledger, error) {
	if l == nil || dir == "" || l.dir != dir || base.dir != dir ||
		l.pageSession == nil || l.parent == nil || base.page == nil {
		return nil, fmt.Errorf("%w: material continuation mount does not match the child", ErrLedgerChanged)
	}
	source := l.parent
	if parentDir == "" || parentDir == dir || source.dir != parentDir || base.ParentDir() != parentDir ||
		source.parent != nil || source.pageSession != nil || source.session == nil {
		return nil, fmt.Errorf("%w: material continuation mount does not match the original source", ErrLedgerChanged)
	}
	if len(l.checks) != 0 || len(l.materialChecks) != 0 || len(source.checks) != 0 || len(source.materialChecks) != 0 {
		return nil, fmt.Errorf("%w: material continuation mount requires default checks", ErrLedgerChanged)
	}
	parent := NewLedger(parentDir)
	parent.session = source.session
	return NewContinuationLedger(dir, parent), nil
}

func newContinuationSession() *timeline.Session {
	return timeline.NewAppendSession(acceptanceWorld(nil, nil, pageWorldID, MaxEntries, false).Rule())
}

func (s Snapshot) Continuation() (PageSource, bool) {
	if s.page == nil {
		return PageSource{}, false
	}
	source := s.page.source
	source.Selected = slices.Clone(source.Selected)
	return source, true
}

// Parent gives a separate evidence view. Local tasks and claims never fall
// back to it; only Prerequisites participate in the child dependency resolver.
func (s Snapshot) Parent() (Snapshot, bool) {
	if s.page == nil {
		return Snapshot{}, false
	}
	parent := s.page.parent
	// Entries contain pointers and slices. Do not expose the resolver's copy.
	encoded, err := json.Marshal(parent.Log)
	if err != nil {
		panic(err) // The log already replayed canonical JSON entries.
	}
	parent.Log = nil
	if err := json.Unmarshal(encoded, &parent.Log); err != nil {
		panic(err)
	}
	parent.data = make(map[Ref]Entry, len(parent.Log))
	for _, record := range parent.Log {
		parent.data[record.Ref] = record.Entry
	}
	return parent, true
}

func (s Snapshot) ParentDir() string {
	if s.page == nil {
		return ""
	}
	return s.page.parent.dir
}

// Prerequisites lists source approvals separately from local Rows and RowAt.
func (s Snapshot) Prerequisites() []Row {
	if s.page == nil {
		return nil
	}
	rows := make([]Row, 0, len(s.page.inherited))
	for key := range s.page.inherited {
		row := s.page.parent.row(s.page.parent.state.Tasks[key])
		row.Question.Check = slices.Clone(row.Question.Check)
		row.Question.Scope = slices.Clone(row.Question.Scope)
		row.Question.Needs = slices.Clone(row.Question.Needs)
		submission := *row.Submission
		row.Submission = &submission
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Task < rows[j].Task })
	return rows
}

// ContinuationRows plans exactly the named unfinished questions and the
// read-only closure of passed ones. Callers can check their originals and
// external material evidence before NextPage.
func (s Snapshot) ContinuationRows(selected ...string) ([]Row, []Row, error) {
	if s.page != nil || s.legacy || s.historicalRefusal != "" || !s.IntakeClosed() || !s.Sealed() {
		return nil, nil, errors.New("continuation requires an intake-closed, sealed original modern ledger")
	}
	if release := s.data[s.state.Release].Release; release == nil || release.MaxUSDCents != 0 {
		return nil, nil, errors.New("continuation requires an explicit zero-cost source release")
	}
	if len(selected) == 0 || len(selected) > rules.TaskLimit {
		return nil, nil, errors.New("continuation requires one or more explicitly selected unfinished question IDs")
	}
	chosen := make(map[string]bool, len(selected))
	for _, id := range selected {
		row, ok := s.RowAt(len(s.Log), id)
		if !ok || row.Status == Passed || row.Status == Pending || row.Claim != nil || chosen[id] {
			return nil, nil, fmt.Errorf("continuation question %q must be a distinct unfinished source question", id)
		}
		chosen[id] = true
	}
	var local, inherited []Row
	visiting, visited := make(map[string]bool), make(map[string]bool)
	var visit func(string, bool) error
	visit = func(id string, requirePassed bool) error {
		row, ok := s.RowAt(len(s.Log), id)
		if !ok || row.Question.Material == "" || row.Question.MaterialChecker != "" {
			return fmt.Errorf("continuation question %q is not a manual material source question", id)
		}
		passed := row.Status == Passed
		if requirePassed && !passed {
			return fmt.Errorf("passed source prerequisite has unfinished dependency %q", id)
		}
		if !passed && !chosen[id] {
			return fmt.Errorf("unfinished dependency %q must also be explicitly selected", id)
		}
		if visiting[id] {
			return fmt.Errorf("continuation dependency cycle at %q", id)
		}
		if visited[id] {
			return nil
		}
		visiting[id] = true
		for _, need := range row.Question.Needs {
			if err := visit(need, passed); err != nil {
				return err
			}
		}
		delete(visiting, id)
		visited[id] = true
		if passed {
			inherited = append(inherited, row)
		} else {
			local = append(local, row)
		}
		return nil
	}
	for _, id := range selected {
		if err := visit(id, false); err != nil {
			return nil, nil, err
		}
	}
	sort.Slice(local, func(i, j int) bool { return local[i].Task < local[j].Task })
	sort.Slice(inherited, func(i, j int) bool { return inherited[i].Task < inherited[j].Task })
	return local, inherited, nil
}

type continuationPage struct {
	source    PageSource
	parent    Snapshot
	plan      rules.PagePlan
	questions []Entry
	inherited map[Ref]Use
	replay    *materialParentReplay
}

func openPageSource(parent *Ledger, replay *materialParentReplay) (Snapshot, error) {
	if parent == nil || parent.pageSession != nil {
		return Snapshot{}, errors.New("continuation requires the original source ledger, not another page")
	}
	kind, err := parent.cutKind()
	if err != nil {
		return Snapshot{}, fmt.Errorf("open continuation source: %w", err)
	}
	if kind != worldID {
		return Snapshot{}, errors.New("continuation requires an original modern source ledger")
	}
	source, err := parent.open(replay)
	if err != nil {
		return Snapshot{}, fmt.Errorf("verify continuation source: %w", err)
	}
	return source, nil
}

func projectPage(source PageSource, parent Snapshot) (*continuationPage, error) {
	if source.ParentWorld != worldID || source.ParentDigest != parent.Digest || source.ParentSteps != len(parent.Log) {
		return nil, errors.New("continuation source head or length does not match")
	}
	if !validRef(source.Nonce) || !slices.IsSorted(source.Selected) {
		return nil, errors.New("invalid continuation nonce or selection")
	}
	local, inherited, err := parent.ContinuationRows(source.Selected...)
	if err != nil {
		return nil, err
	}
	page := &continuationPage{source: source, parent: parent, inherited: make(map[Ref]Use, len(inherited))}
	page.plan.Release = parent.state.Release
	for _, row := range local {
		question := row.Question
		entry := Entry{Task: row.Task, Question: &question, Page: source.Nonce}
		page.questions = append(page.questions, entry)
		page.plan.Questions = append(page.plan.Questions, entryRef(entry))
	}
	for _, row := range inherited {
		key := hash([]byte(row.Task))
		page.plan.Prerequisites = append(page.plan.Prerequisites, key)
		page.inherited[key] = Use{Task: row.Task, Submission: row.Ticket, CheckInput: row.Submission.CheckInput}
	}
	return page, nil
}

func (p *continuationPage) seedFacts(f *facts) {
	f.PagePlan = &p.plan
	f.Families = p.parent.state.Families
}

// NextPage checks the exact source snapshot the caller vetted and publishes
// a complete page at a new path. No writer opens the source.
func (l *Ledger) NextPage(dir string, base Snapshot, selected ...string) (*Ledger, error) {
	return l.NextPageWithSetup(dir, base, nil, selected...)
}

// NextPageWithSetup allows the caller to write and verify resident originals
// in the staged directory before publication. A failed setup publishes nothing.
func (l *Ledger) NextPageWithSetup(dir string, base Snapshot, setup func(stageDir string) error, selected ...string) (*Ledger, error) {
	parent, err := openPageSource(l, nil)
	if err != nil {
		return nil, err
	}
	if base.dir != l.dir || base.Digest != parent.Digest || len(base.Log) != len(parent.Log) {
		return nil, ErrLedgerChanged
	}
	ids := slices.Clone(selected)
	slices.Sort(ids)
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	source := PageSource{ParentWorld: worldID, ParentDigest: parent.Digest, ParentSteps: len(parent.Log),
		Selected: ids, Nonce: Ref(hex.EncodeToString(nonce[:]))}
	page, err := projectPage(source, parent)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return nil, fmt.Errorf("create continuation destination: %w", err)
	}
	temp, err := os.MkdirTemp(filepath.Dir(dir), ".oh-continuation-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(temp)
	stage := NewContinuationLedger(temp, l)
	seed := Entry{Page: source.Nonce, Continuation: &source}
	seeded, err := stage.append(Snapshot{dir: temp, page: page}, append([]Entry{seed}, page.questions...))
	if err != nil {
		return nil, err
	}
	if setup != nil {
		if err := setup(temp); err != nil {
			return nil, err
		}
		verified, err := stage.Open()
		if err != nil {
			return nil, err
		}
		if verified.Digest != seeded.Digest {
			return nil, ErrLedgerChanged
		}
	}
	if err := os.Rename(temp, dir); err != nil {
		return nil, err
	}
	return NewContinuationLedger(dir, l), nil
}
