// Package rules reduces acceptance facts without doing I/O or importing ORIGIN.
package rules

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

type Ref string

type Kind string

const (
	Fix      Kind = "fix"
	Feature  Kind = "feature"
	Refactor Kind = "refactor"
	Research Kind = "research"
)

// Check runs inside replay. Its versioned name and deterministic behavior
// must remain stable. It cannot depend on programs, network, disk or clocks.
type Check func(input []byte) (result []byte, err error)

type ReplayProof struct {
	Input  []byte `json:"input"`
	Result Ref    `json:"result"`
}

const (
	Question     = "question"
	Submission   = "submission"
	Verification = "verification"
	Waste        = "waste"
	Claim        = "claim"
	Release      = "release"
	Continuation = "continuation"

	TaskLimit   = 40
	IntakeLimit = 280
	EntryLimit  = 300
	Steps       = 900 // Native v2 header, including volumes written before EntryLimit.
)

// Facts contains only what the deterministic world rule needs. The full
// entry, including words, identities and test receipt, is outside the state.
type Facts struct {
	Ref        Ref          `json:"ref"`
	Task       Ref          `json:"task"`
	Action     string       `json:"action"`
	Problem    string       `json:"problem,omitempty"`
	Kind       Kind         `json:"kind,omitempty"`
	Needs      []Ref        `json:"needs,omitempty"`
	Check      Ref          `json:"check,omitempty"`
	Checker    Ref          `json:"checker,omitempty"`
	CheckInput Ref          `json:"checkInput,omitempty"`
	Base       string       `json:"base,omitempty"`
	Commit     string       `json:"commit,omitempty"`
	Tree       string       `json:"tree,omitempty"`
	Scope      Ref          `json:"scope,omitempty"`
	Actor      Ref          `json:"actor,omitempty"`
	Family     Ref          `json:"family,omitempty"`
	Decider    Ref          `json:"decider,omitempty"`
	Submission Ref          `json:"submission,omitempty"`
	Tested     bool         `json:"tested,omitempty"`
	Green      bool         `json:"green,omitempty"`
	Red        bool         `json:"red,omitempty"`
	RedCode    Ref          `json:"redCode,omitempty"`
	Approved   bool         `json:"approved,omitempty"`
	Proof      *ReplayProof `json:"proof,omitempty"`
	Output     Ref          `json:"output,omitempty"`
	Claim      Ref          `json:"claim,omitempty"`
	Families   []Ref        `json:"families,omitempty"`
	Strict     bool         `json:"strict,omitempty"`
	SameTeam   bool         `json:"sameTeam,omitempty"`
	Drain      bool         `json:"drain,omitempty"`
	GuardPass  bool         `json:"guardPass,omitempty"`
	Bound      bool         `json:"bound,omitempty"` // Submission tickets include the question; authorship follows the tested subject.

	Material        Ref       `json:"material,omitempty"`        // Source named by the question.
	MaterialSubject Ref       `json:"materialSubject,omitempty"` // Manifest tested by a material receipt.
	MaterialChecker Ref       `json:"materialChecker,omitempty"`
	ClaimPacket     Ref       `json:"claimPacket,omitempty"`
	Page            Ref       `json:"page,omitempty"`
	PagePlan        *PagePlan `json:"pagePlan,omitempty"`
}

// PagePlan is the small reducer projection of an independently verified
// source. A prerequisite is not a local task and has no writable state.
type PagePlan struct {
	Release       Ref   `json:"release"`
	Questions     []Ref `json:"questions"`
	Prerequisites []Ref `json:"prerequisites,omitempty"`
}

type State struct {
	Last      Ref           `json:"last,omitempty"`
	Rejection string        `json:"rejection,omitempty"`
	Tasks     map[Ref]*Task `json:"tasks"`
	Release   Ref           `json:"release,omitempty"`
	Families  []Ref         `json:"families,omitempty"`
	Page      Ref           `json:"page,omitempty"`
	PagePlan  *PagePlan     `json:"pagePlan,omitempty"`
}

type Task struct {
	Question    Ref    `json:"q"`
	Kind        Kind   `json:"k"`
	Check       Ref    `json:"c"`
	Checker     Ref    `json:"checker,omitempty"`
	CheckInput  Ref    `json:"input,omitempty"`
	Base        string `json:"b,omitempty"`
	RedCode     Ref    `json:"redCode"`
	Needs       []Ref  `json:"n,omitempty"`
	Submission  Ref    `json:"s,omitempty"`
	Ticket      Ref    `json:"ticket,omitempty"`
	TicketBound bool   `json:"ticketBound,omitempty"`
	Commit      string `json:"o,omitempty"`
	Tree        string `json:"t,omitempty"`
	Scope       Ref    `json:"p,omitempty"`
	Actor       Ref    `json:"a,omitempty"`
	Family      Ref    `json:"f,omitempty"`
	Review      Ref    `json:"r,omitempty"`
	Green       Ref    `json:"g,omitempty"`
	Expired     Ref    `json:"x,omitempty"`
	Blocked     Ref    `json:"w,omitempty"`
	Claim       Ref    `json:"claim,omitempty"`
	ClaimEntry  Ref    `json:"claimEntry,omitempty"`
	Holder      Ref    `json:"holder,omitempty"`
	House       Ref    `json:"house,omitempty"`
	Material    Ref    `json:"material,omitempty"`

	MaterialChecker  Ref `json:"materialChecker,omitempty"`
	ClaimPacket      Ref `json:"claimPacket,omitempty"`
	SubmissionPacket Ref `json:"submissionPacket,omitempty"`
}

func (s *State) IntakeClosed(completed int) bool {
	// A new claim uses one step now and may require submission and review.
	return completed >= IntakeLimit || s.MustSettle(completed+3)
}

func (s *State) Sealed(completed int) bool {
	if s.IntakeClosed(completed) {
		return s.Outstanding() == 0
	}
	if len(s.Tasks) < TaskLimit {
		return false
	}
	for _, task := range s.Tasks {
		if task.Claim != "" || task.pending() ||
			(task.Blocked == "" && (task.Submission == "" || task.Expired != "")) {
			return false
		}
	}
	return true
}

func (s *State) Outstanding() int {
	n := 0
	for _, task := range s.Tasks {
		if task.Claim != "" || task.pending() {
			n++
		}
	}
	return n
}

// Keep room for a submission and receipt per open task and one future
// scope invalidation per row. Refusals outside this reserve stay in the log.
func (s *State) MustSettle(step int) bool {
	return EntryLimit-step < 2*s.Outstanding()+len(s.Tasks)
}

func (s *State) Apply(step int, f Facts, checks map[Ref]Check, legacy bool, materialRegistry ...map[Ref]MaterialCheck) string {
	if f.Problem != "" {
		return f.Problem
	}
	if f.Action == Continuation {
		if step != 1 || s.Page != "" || !ValidRef(f.Page) || f.PagePlan == nil || f.PagePlan.Release == "" ||
			len(f.PagePlan.Questions) == 0 || len(f.PagePlan.Questions) > TaskLimit || len(f.Families) == 0 {
			return "invalid-continuation"
		}
		s.Page, s.PagePlan = f.Page, f.PagePlan
		s.Release, s.Families = f.PagePlan.Release, f.Families
		return ""
	}
	if s.PagePlan != nil {
		if f.Page != s.Page {
			return "wrong-continuation-page"
		}
		question := step - 2
		if question < 0 {
			return "invalid-continuation"
		}
		if question < len(s.PagePlan.Questions) {
			if f.Action != Question || f.Ref != s.PagePlan.Questions[question] {
				return "wrong-continuation-question"
			}
		} else if f.Action == Question || f.Action == Release {
			return "continuation-scope-locked"
		}
	}
	task := s.Tasks[f.Task]
	var materialChecks map[Ref]MaterialCheck
	if len(materialRegistry) > 0 {
		materialChecks = materialRegistry[0]
	}
	if legacy && (f.Action == Claim || f.Action == Release || f.Claim != "") {
		return "unsupported-legacy-entry"
	}
	if !legacy {
		closed := step-1 >= IntakeLimit || len(s.Tasks) >= TaskLimit
		if f.Drain {
			// The row limit stops questions, not work on registered rows.
			if f.Action == Question && len(s.Tasks) >= TaskLimit {
				return "volume-intake-closed"
			}
			closed = s.IntakeClosed(step - 1)
		}
		if closed && !settles(task, f) {
			return "volume-intake-closed"
		}
	}
	if f.Action == Release {
		if s.Release != "" {
			return "already-released"
		}
		for _, row := range s.Tasks {
			if row.Submission != "" {
				return "work-already-submitted"
			}
		}
		s.Release, s.Families = f.Ref, f.Families
		return ""
	}
	if f.Action == Question {
		if task != nil {
			return "question-already-exists"
		}
		if f.Checker != "" && checks[f.Checker] == nil {
			return "unknown-checker"
		}
		if f.Material != "" && (legacy || !ValidRef(f.Material) || f.Kind != Research || f.Base != "" || f.Checker != "") {
			return "invalid-material-question"
		}
		if f.MaterialChecker != "" {
			if f.Material == "" {
				return "invalid-material-checker"
			}
			check := materialChecks[f.MaterialChecker]
			if check.Run == nil {
				return "unknown-material-checker"
			}
			if _, ok := s.materialDependency(f.Needs, f.Material, check); !ok {
				return "material-precedent-mismatch"
			}
		}
		if !s.dependencyDomainsMatch(f) {
			return "dependency-domain-mismatch"
		}
		s.Tasks[f.Task] = &Task{Question: f.Ref, Kind: f.Kind, Check: f.Check, Base: f.Base, RedCode: f.RedCode,
			Needs: f.Needs, Checker: f.Checker, Material: f.Material, MaterialChecker: f.MaterialChecker}
		return ""
	}
	if task == nil {
		return "unknown-question"
	}
	switch f.Action {
	case Claim:
		return s.claim(step, task, f)
	case Submission:
		if !s.dependenciesPassed(task) {
			return "dependency-not-passed"
		}
		if task.Material != "" {
			if f.Commit != "" || f.Tree != "" || !ValidRef(f.CheckInput) || !f.Bound || !f.Strict {
				return "invalid-material-submission"
			}
			if f.Scope != task.Material {
				return "wrong-material-source"
			}
		}
		if (task.Material != "" || s.Release != "" || f.Claim != "") && !task.heldBy(f) {
			return "wrong-claim"
		}
		if task.Checker != "" && f.CheckInput == "" {
			return "missing-check-input"
		}
		if task.Submission != "" {
			s.expireUsers(f.Task, f.Ref)
		}
		task.Submission, task.Commit, task.Tree, task.Scope = f.Ref, f.Commit, f.Tree, f.Scope
		task.Ticket = Ticket(step, f.Ref)
		task.TicketBound = f.Bound
		if f.Bound {
			task.Ticket = SubmissionTicket(step, task.Question, f.Ref)
		}
		task.Actor, task.Family, task.CheckInput = f.Actor, f.Family, f.CheckInput
		task.SubmissionPacket = task.ClaimPacket
		task.Review, task.Green, task.Expired, task.Blocked = "", "", "", ""
		task.clearClaim()
	case Verification:
		if s.Release != "" && task.Review != "" {
			return "already-reviewed"
		}
		return s.verify(task, f, checks, materialChecks[task.MaterialChecker])
	case Waste:
		return s.waste(task, f)
	default:
		return "unknown-action"
	}
	return ""
}

func settles(task *Task, f Facts) bool {
	if task == nil {
		return false
	}
	switch f.Action {
	case Submission:
		return task.Claim != ""
	case Verification:
		return task.pending()
	case Waste:
		return f.Scope != "" || task.Claim != "" || task.pending()
	default:
		return false
	}
}

func (s *State) claim(step int, task *Task, f Facts) string {
	packetValid := task.MaterialChecker == "" || ValidRef(f.ClaimPacket)
	if why := s.claimRefusal(task, f.Family, packetValid); why != "" {
		return why
	}
	task.Claim, task.ClaimEntry = Ticket(step, f.Ref), f.Ref
	task.Holder, task.House = f.Actor, f.Family
	task.ClaimPacket = f.ClaimPacket
	return ""
}

// ClaimRefusal checks whether a packet may be prepared for this row and family.
// Apply still validates the actual packet and all append-time conditions.
func (s *State) ClaimRefusal(task, family Ref) string {
	row := s.Tasks[task]
	if row == nil {
		return "unknown-question"
	}
	return s.claimRefusal(row, family, true)
}

func (s *State) claimRefusal(task *Task, family Ref, packetValid bool) string {
	if s.Release == "" {
		return "not-released"
	}
	if task.Claim != "" || task.pending() || task.Passed() {
		return "question-unavailable"
	}
	if !s.dependenciesPassed(task) {
		return "dependency-not-passed"
	}
	if !packetValid {
		return "invalid-claim"
	}
	if !slices.Contains(s.Families, family) {
		return "family-not-released"
	}
	return ""
}

// Questions may name dependencies not yet registered. Check both directions
// so a forward reference cannot later resolve to a question in another domain.
func (s *State) dependencyDomainsMatch(f Facts) bool {
	for _, id := range f.Needs {
		if row := s.Tasks[id]; row != nil && !sameDomain(row.Material, f.Material) {
			return false
		}
	}
	for _, row := range s.Tasks {
		if !sameDomain(row.Material, f.Material) && slices.Contains(row.Needs, f.Task) {
			return false
		}
	}
	return true
}

func sameDomain(a, b Ref) bool { return (a == "") == (b == "") }

func (s *State) dependenciesPassed(task *Task) bool {
	for _, id := range task.Needs {
		if s.PagePlan != nil && task.Material != "" && slices.Contains(s.PagePlan.Prerequisites, id) {
			continue
		}
		if upstream := s.Tasks[id]; upstream == nil || !sameDomain(upstream.Material, task.Material) || !upstream.Passed() {
			return false
		}
	}
	return true
}

func (s *State) verify(task *Task, f Facts, checks map[Ref]Check, materialCheck MaterialCheck) string {
	ticket := task.Ticket
	if f.Bound {
		ticket = task.ReviewTicket()
	}
	if task.Submission == "" || f.Submission != ticket || f.Tree != task.Tree || f.Commit != task.Commit {
		return "wrong-submission"
	}
	if task.Material != "" {
		if !f.Bound || !f.Strict || !ValidRef(f.MaterialSubject) || f.MaterialSubject != task.CheckInput {
			return "wrong-material-receipt"
		}
	} else if f.MaterialSubject != "" {
		return "wrong-check"
	}
	if task.Expired != "" || task.Blocked != "" {
		return "submission-not-current"
	}
	if f.Strict && f.SameTeam {
		return "not-independent"
	}
	if task.Checker == "" {
		if f.Actor == task.Actor || f.Family == task.Family || f.Decider == task.Actor {
			return "not-independent"
		}
	} else {
		check := checks[task.Checker]
		if f.Proof == nil || check == nil || BytesDigest(f.Proof.Input) != task.CheckInput {
			return "recomputation-mismatch"
		}
		result, err := check(f.Proof.Input)
		if err != nil || BytesDigest(result) != f.Proof.Result || f.Proof.Result != f.Output {
			return "recomputation-mismatch"
		}
	}
	if !f.Tested || f.Check != task.Check {
		return "wrong-check"
	}
	// An explicitly non-green independent rejection may close a bad piece
	// without a proof. Every claimed approval or successful receipt must be
	// recomputed, including failed attempts to pass off a forged proof.
	if task.MaterialChecker != "" && (f.Approved || f.Green || f.Proof != nil) {
		if reason := s.verifyMaterial(task, f, materialCheck); reason != "" {
			return reason
		}
	}
	task.Review = f.Ref
	task.Green = ""
	if f.Green && f.Approved && (!task.requiresRed() || task.WasRed(f)) {
		task.Green = f.Ref
	} else {
		s.expireUsers(f.Task, f.Ref)
	}
	return ""
}

func (s *State) waste(task *Task, f Facts) string {
	if task.Material != "" && f.Scope != "" {
		return "scope-observation-requires-git"
	}
	if f.Claim != "" || (f.Scope == "" && (task.Claim != "" || (f.Strict && s.Release != ""))) {
		if !task.heldBy(f) {
			return "wrong-claim"
		}
		task.clearClaim()
		task.Blocked = f.Ref
		return ""
	}
	if task.Ticket != f.Submission {
		return "wrong-submission"
	}
	if f.Scope != "" {
		if task.Submission == "" || task.Scope == f.Scope || task.Expired != "" || task.Blocked != "" {
			return "scope-not-changed"
		}
		task.Expired = f.Ref
	} else {
		if task.Actor != "" && task.Actor != f.Actor {
			return "not-the-worker"
		}
		// A submission reference identifies the work; it does not give
		// its author the right to withdraw an independent approval.
		if f.GuardPass && task.Passed() {
			return "already-passed"
		}
		task.Blocked = f.Ref
	}
	s.expireUsers(f.Task, f.Ref)
	return ""
}

func (s *State) expireUsers(upstream, cause Ref) {
	for key, task := range s.Tasks {
		current := task.Submission != "" && task.Expired == "" && task.Blocked == ""
		if !current && task.Claim == "" {
			continue
		}
		for _, need := range task.Needs {
			if need == upstream {
				task.clearClaim()
				if current {
					task.Expired = cause
				}
				s.expireUsers(key, cause)
				break
			}
		}
	}
}

func (t *Task) Passed() bool {
	return t.Green != "" && t.Expired == "" && t.Blocked == ""
}

func (t *Task) pending() bool {
	return t.Submission != "" && t.Review == "" && t.Expired == "" && t.Blocked == ""
}

func (t *Task) heldBy(f Facts) bool {
	return t.Claim != "" && t.Claim == f.Claim && t.Holder == f.Actor && t.House == f.Family
}

func (t *Task) clearClaim() {
	t.Claim, t.ClaimEntry, t.Holder, t.House, t.ClaimPacket = "", "", "", "", ""
}

func (t *Task) requiresRed() bool { return t.Kind == Fix || t.Kind == Feature }

func (t *Task) WasRed(f Facts) bool { return f.Red && f.Base == t.Base && f.RedCode == t.RedCode }

func Ticket(step int, ref Ref) Ref {
	return BytesDigest([]byte(fmt.Sprintf("%d:%s", step, ref)))
}

func SubmissionTicket(step int, question, submission Ref) Ref {
	return bindTicket(question, Ticket(step, submission))
}

// ReviewTicket binds a legacy submission to its question without changing
// the stored ticket or requiring another claim and submission.
func (t *Task) ReviewTicket() Ref {
	if t.Ticket == "" || t.TicketBound {
		return t.Ticket
	}
	return bindTicket(t.Question, t.Ticket)
}

func bindTicket(question, ticket Ref) Ref {
	return BytesDigest([]byte("question:" + string(question) + ":" + string(ticket)))
}

func BytesDigest(data []byte) Ref { return Ref(fmt.Sprintf("%x", sha256.Sum256(data))) }

func ValidRef(ref Ref) bool {
	_, err := hex.DecodeString(string(ref))
	return err == nil && len(ref) == 64 && string(ref) == strings.ToLower(string(ref))
}
