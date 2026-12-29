package oh

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh/rules"
	"github.com/origin-realm/origin/worldpack/pack"
)

const (
	legacySteps = 300
	legacyID    = "oh-acceptance-v1"
	worldID     = "oh-acceptance-v2"
	pageWorldID = "oh-acceptance-page-v1"
	MaxEntries  = rules.EntryLimit
)

type Check = rules.Check
type ReplayProof = rules.ReplayProof
type facts = rules.Facts
type state = rules.State

const (
	setQuestion = rules.Question
	submitWork  = rules.Submission
	verifyWork  = rules.Verification
	wasteWork   = rules.Waste
)

func entryFacts(e Entry) facts {
	return entryFactsFor(e, state{})
}

// Only an admitted question selects the material interpretation. In
// particular an old refused entry with empty Git IDs keeps its original facts.
func entryFactsFor(e Entry, board state) facts {
	f := facts{Ref: entryRef(e), Task: hash([]byte(e.Task)), Page: e.Page}
	if e.Continuation != nil {
		f.Action = rules.Continuation
		if e.Task != "" || e.Question != nil || e.Submission != nil || e.Verification != nil ||
			e.Waste != nil || e.Claim != nil || e.Release != nil {
			f.Problem = "invalid-continuation"
		}
		return f
	}
	if strings.TrimSpace(e.Task) != e.Task || (e.Task == "") != (e.Release != nil) {
		f.Problem = "invalid-task"
		return f
	}
	task := board.Tasks[f.Task]
	material := task != nil && task.Material != ""
	checkedMaterial := material && task.MaterialChecker != ""
	count := 0
	if e.Question != nil {
		count++
		fillQuestion(&f, e.Question)
	}
	if s := e.Submission; s != nil {
		count++
		f.Action, f.Commit, f.Tree, f.Scope, f.CheckInput = submitWork, s.Commit, s.Tree, s.Scope, s.CheckInput
		f.Actor, f.Family = identity(s.By.Name), identity(s.By.Family)
		f.Claim = s.Claim
		versioned := gitID(s.Commit) && gitID(s.Tree) && (s.CheckInput == "" || validRef(s.CheckInput))
		if material {
			versioned = s.Commit == "" && s.Tree == "" && validRef(s.CheckInput)
		}
		if !versioned || !validRef(s.Scope) || !s.By.valid() || (s.Claim != "" && !validRef(s.Claim)) {
			f.Problem = "invalid-submission"
		}
	}
	if v := e.Verification; v != nil {
		count++
		fillReview(&f, v, material, checkedMaterial)
	}
	if w := e.Waste; w != nil {
		count++
		f.Action, f.Submission = wasteWork, w.Submission
		f.Scope, f.Claim = w.Scope, w.Claim
		if w.Scope != "" {
			if !validRef(w.Scope) || !gitID(w.At) || w.Reason != "" || w.By != (Actor{}) || w.Claim != "" {
				f.Problem = "invalid-scope-observation"
			}
		} else {
			f.Actor, f.Family = identity(w.By.Name), ""
			f.GuardPass = w.Claim == ""
			if w.Claim != "" {
				f.Family = identity(w.By.Family)
			}
			if !w.By.valid() || strings.TrimSpace(w.Reason) == "" || w.At != "" ||
				(w.Claim != "" && (!validRef(w.Claim) || w.Submission != "")) {
				f.Problem = "invalid-blocked-report"
			}
		}
	}
	if c := e.Claim; c != nil {
		count++
		f.Action, f.Actor, f.Family = rules.Claim, identity(c.By.Name), identity(c.By.Family)
		if checkedMaterial {
			f.ClaimPacket = c.Packet
		}
		if !c.By.valid() || strings.TrimSpace(c.Model) == "" || !validRef(c.Packet) {
			f.Problem = "invalid-claim"
		}
	}
	if r := e.Release; r != nil {
		count++
		fillRelease(&f, r)
	}
	if count != 1 {
		f.Problem = "expected-one-action"
	}
	return f
}

func fillRelease(f *facts, r *Release) {
	f.Action = rules.Release
	if r.Households < 1 || r.Households > rules.TaskLimit || r.MaxUSDCents < 0 ||
		strings.TrimSpace(r.DecidedBy) == "" || len(r.Families) == 0 || len(r.Families) > r.Households {
		f.Problem = "invalid-release"
		return
	}
	seen := make(map[Ref]bool)
	for _, family := range r.Families {
		key := identity(family)
		if strings.TrimSpace(family) == "" || seen[key] {
			f.Problem = "invalid-release"
			return
		}
		seen[key] = true
		f.Families = append(f.Families, key)
	}
}

func fillQuestion(f *facts, q *Question) {
	f.Action, f.Kind, f.Check, f.Base = setQuestion, q.Kind, Digest(q.Check), q.Base
	f.Material = q.Material
	if q.MaterialChecker != "" {
		f.MaterialChecker = hash([]byte(q.MaterialChecker))
		if q.Material == "" || strings.TrimSpace(q.MaterialChecker) != q.MaterialChecker {
			f.Problem = "invalid-material-checker"
			return
		}
	}
	f.RedCode = Digest(q.FailureCode())
	if q.Checker != "" {
		f.Checker = hash([]byte(q.Checker))
	}
	if strings.TrimSpace(q.Words) == "" || len(q.Check) == 0 || q.Check[0] == "" ||
		!validScope(q.Scope) || len(q.Scope) == 0 || (q.Base != "" && !gitID(q.Base)) ||
		q.FailureCode() < 1 || q.FailureCode() > 125 {
		f.Problem = "invalid-question"
		return
	}
	if q.Material != "" && (!validRef(q.Material) || q.Kind != Research || q.Base != "" ||
		q.Checker != "" || q.RedContains != "" || q.RedExit != 0) {
		f.Problem = "invalid-material-question"
		return
	}
	switch q.Kind {
	case Fix, Feature:
		if !gitID(q.Base) || strings.TrimSpace(q.RedContains) == "" {
			f.Problem = "missing-baseline"
		}
	case Refactor, Research:
	default:
		f.Problem = "invalid-kind"
	}
	seen := map[Ref]bool{f.Task: true}
	for _, d := range q.Needs {
		key := hash([]byte(d))
		if d == "" || seen[key] {
			f.Problem = "invalid-dependency"
			return
		}
		seen[key] = true
		f.Needs = append(f.Needs, key)
	}
}

func fillReview(f *facts, v *Verification, material, checkedMaterial bool) {
	f.Action, f.Submission, f.Approved, f.Proof = verifyWork, v.Submission, v.Approved, v.Proof
	f.Commit, f.Tree = v.Commit, v.Tree
	f.Actor, f.Family = identity(v.By.Name), identity(v.By.Family)
	f.Decider = identity(v.DecidedBy)
	if !validRef(v.Submission) || !v.By.valid() || strings.TrimSpace(v.DecidedBy) == "" ||
		(!v.Approved && strings.TrimSpace(v.Reason) == "") {
		f.Problem = "invalid-review"
	}
	if material && (v.Commit != "" || v.Tree != "" || v.Before != nil || v.BeforeRed || (!checkedMaterial && v.Proof != nil)) {
		f.Problem = "invalid-material-review"
	}
	if v.After == nil {
		return
	}
	f.Check = Digest(v.After.Predicate.Command)
	f.Output = v.After.Predicate.Output
	if material {
		f.MaterialSubject = v.After.materialSubject()
		f.Tested = f.MaterialSubject != ""
		f.Green = f.Tested && v.After.Predicate.ExitCode == 0
		return
	}
	commit, tree := v.After.subject()
	f.Tested = commit == f.Commit && tree == f.Tree && v.After.valid()
	f.Green = f.Tested && v.After.Predicate.ExitCode == 0
	if v.Before != nil {
		before, tree := v.Before.subject()
		if v.Before.valid() && Digest(v.Before.Predicate.Command) == f.Check && before != f.Commit && tree != f.Tree {
			f.Base = before
			f.Red = v.BeforeRed
			f.RedCode = Digest(v.Before.Predicate.ExitCode)
		}
	}
}

func world(checks map[Ref]Check, materials map[Ref]rules.MaterialCheck, legacy bool) pack.World {
	id, steps := worldID, rules.Steps
	if legacy {
		id, steps = legacyID, legacySteps
	}
	return acceptanceWorld(checks, materials, id, steps, legacy)
}

func acceptanceWorld(checks map[Ref]Check, materials map[Ref]rules.MaterialCheck, id string, steps int, legacy bool) pack.World {
	page := id == pageWorldID
	return pack.World{ID: id, Name: "Oh acceptance", StepUnit: "entry", Steps: steps,
		Initial: func() ([]byte, error) { return json.Marshal(state{Tasks: make(map[Ref]*rules.Task)}) },
		Advance: func(step int, previous, input []byte) ([]byte, error) {
			var next state
			var f facts
			if err := json.Unmarshal(previous, &next); err != nil {
				return nil, err
			}
			if err := json.Unmarshal(input, &f); err != nil || !validRef(f.Ref) || !validRef(f.Task) {
				return nil, fmt.Errorf("invalid acceptance entry")
			}
			if page {
				if !validRef(f.Page) || !f.Strict || !f.Bound || !f.Drain ||
					(step == 1) != (f.Action == rules.Continuation) {
					return nil, fmt.Errorf("invalid continuation entry at step %d", step)
				}
			} else if f.Page != "" || f.PagePlan != nil || f.Action == rules.Continuation {
				return nil, fmt.Errorf("continuation entry requires a continuation ledger")
			}
			if f.Problem == "" && f.Action == setQuestion && f.MaterialChecker != "" && materials[f.MaterialChecker].Run == nil {
				return nil, fmt.Errorf("material checker %s unavailable; cannot replay", f.MaterialChecker)
			}
			next.Last = f.Ref
			next.Rejection = next.Apply(step, f, checks, legacy, materials)
			return json.Marshal(next)
		},
		Change: func(_ int, _, _ []byte) ([]byte, error) {
			return nil, fmt.Errorf("the acceptance world only accepts journal entries")
		},
	}
}
