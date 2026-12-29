// Package pack describes a deterministic world. No driver owns its controls.
package pack

import (
	"context"
	"encoding/json"

	"github.com/origin-realm/origin/worldpack/timeline"
)

type Control struct {
	Key      string   `json:"key"`
	Name     string   `json:"name"`
	Unit     string   `json:"unit"`
	Note     string   `json:"note,omitempty"`
	Sentence string   `json:"sentence,omitempty"`
	Type     string   `json:"type,omitempty"`
	Min      float64  `json:"min"`
	Max      float64  `json:"max"`
	Choices  []string `json:"choices,omitempty"`
	// AtStart: only a fork from step 0 may change it.
	AtStart bool `json:"at_start,omitempty"`
}
type Metric struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	Unit string `json:"unit"`
}

// StepAmount opts one public absolute amount into a step-by-step comparison.
// Read is a pure getter of the already-projected View for that verified step.
// It must return false for an absent or stale value; a recorded zero is valid.
// A balance, rate or running total is not an amount settled in this step.
type StepAmount struct {
	Metric
	Read func(step int, view map[string]any) (int64, bool)
}

// ResearchStep is evidence for a comparison of one resident at one step.
// Original is empty for a resident's own action. Otherwise Choice is the
// external submission and Outcome is the ruling on it, not on Original.
// Resident is used for matching only and is not part of the public reading.
type ResearchStep struct {
	Resident, Original, Choice, Outcome string
}

// Balance is one thing a world says it keeps: the weighted Sum of viewed
// quantities moves by what In brought, and by nothing else. Only the exam reads
// it; a world that declares none is not examined for this.
type Balance struct {
	Name string             `json:"name"`
	Sum  map[string]float64 `json:"sum"` // viewed key -> weight
	// In is the viewed key naming what came in during a step. Without Amounts
	// it is itself the number; with Amounts it picks one, and every value it
	// takes has to be listed. Only limits the steps on which anything comes in.
	In      string             `json:"in,omitempty"`
	Amounts map[string]float64 `json:"amounts,omitempty"`
	Only    map[string]string  `json:"only,omitempty"`
	Within  float64            `json:"within"` // drift allowed over the whole walk
}

// Legacy describes a previously shipped native journal. Its original
// sealed realm is reopened unchanged. Project never writes into that realm.
type Legacy struct {
	Rule    timeline.Rule
	Project func(previous, current []byte, switched bool) ([]byte, error)
}

// StepIntent describes the action an eligible step would actually try, not
// its outcome. Identity is comparable within a world; empty means the world
// would only record the passage of a step and would not try an action.
type StepIntent struct {
	Identity     string
	Explicit     bool // the input chose that action instead of leaving it to the world
	SingleUse    bool // this input cannot be reapplied from a source interval
	FromOverride bool // an earlier choice set the action; this step did not name it
}

// ReplacementOption is a publicly offered research action, not an outcome
// or a resident answer. Input is the complete native replace_input object.
type ReplacementOption struct {
	ID          string          `json:"id"`
	Description string          `json:"description,omitempty"`
	Input       json.RawMessage `json:"replace_input"`
}

// LocalAnswerKey is reserved for a native local decision, not a public
// control or an input that a research fork may supply or repeat.
const LocalAnswerKey = "residentAnswer"

// LocalChoice is the narrow question and native record encoder of an
// installed seat. It supplies neither an alternate rule nor write authority.
type LocalChoice struct {
	Question any
	Record   func(reply []byte) ([]byte, error)
	// RecordBound records an ordinary validated choice, while binding the
	// exact resident frame that selected it. Only a trusted front door
	// that checks the frame and derives reply from it may call this.
	RecordBound func(reply, frame []byte) ([]byte, error)
	// Trial is nil unless this exact offer opts into the local trial entry.
	Trial *LocalChoiceTrial
}

// ReplayQuestionFactory creates paired native replay and ordinary question
// projections. At zero they are independent standalone projections. At a
// positive completed step the question may use that instance's exact replay
// output once, with the same wire and native recorder as the ordinary question.
type ReplayQuestionFactory func(at int) (timeline.AdvanceFunc, func(step int, previous []byte) (LocalChoice, error))

// LocalChoiceTrial projects one simulated use of an answer encoded by Record
// into the next normal resident-facing question. It has no write authority.
// Valid checks that same restricted projection before it is returned.
// Next and Valid must both be set, or both nil on the last opt-in offer,
// which has no ordinary next question. Only the original answer is open then.
type LocalChoiceTrial struct {
	Next  func(context.Context, []byte) (json.RawMessage, error)
	Valid func(choice string, next json.RawMessage) bool
	// ReplyGuide is the author's optional public description of the original
	// seat's reply object. It describes syntax without suggesting an action.
	ReplyGuide string
}

// World is a versioned rule and its presentation metadata. ID is the durable
// rule identifier; change it when changes to the world would alter replay.
type World struct {
	Legacy             map[string]Legacy
	Declaration        *Declaration
	ID, Name, StepUnit string
	Steps              int
	Controls           []Control
	Metrics            []Metric
	StepAmounts        []StepAmount
	Conserves          []Balance
	Seats              []string
	EventFields        []string
	Initial            func() ([]byte, error)
	Advance            func(step int, prev, input []byte) ([]byte, error)
	Change             func(at int, prev, change []byte) ([]byte, error)
	// HistoryForkControls are public fork edits that need an existing history
	// in a particular state. They are not opening controls or step inputs.
	// The native Change must check availability against the actual cut.
	HistoryForkControls []Control `json:"-"`
	// PrivateForkKey reserves a top-level key at step zero for a native
	// record. Ordinary projections may hide or refuse it; the key grants
	// no authority to decode evidence, admit a change, or carry anything.
	PrivateForkKey string `json:"-"`
	View           func(state []byte) (map[string]any, error)
	// Finished reports an authored terminal state; a world without it keeps its existing step limit.
	Finished func(state []byte) (bool, error)
	// Accepts optionally refuses an input this step would not read. Only the
	// door asks, before a new step is written; replay never does.
	Accepts func(step int, prev, input []byte) error
	// StepIntent opts into replacing one input in a verified sequence. It must
	// be pure, use the same admission and intent resolution as Advance, and
	// accept the empty object if Advance would try a default action. It does
	// not predict success, perform the action, or change the proposed input.
	StepIntent func(step int, prev, input []byte) (StepIntent, error)
	// ReplacementOptions exposes authored actions for a historical research
	// fork at an already verified cut. It must use only this decision's public
	// offers and native input encoder, never later states, outcomes, or private
	// seat data. The host checks each alternative with StepIntent.
	ReplacementOptions func(step int, previous []byte) ([]ReplacementOption, error)
	// BorrowInput opts into using a verified intent as a fresh ordinary action
	// on another cut. It encodes only the action identity, never the source
	// input, decision envelope, or resulting state. StepIntent must also be set.
	BorrowInput func(identity string) ([]byte, error)
	// ReadResearchStep is an opt-in pure getter from an already verified
	// projected view. It must refuse absent, stale or unbound evidence.
	ReadResearchStep func(step int, view map[string]any) (ResearchStep, bool)
	// LocalChoice supplies a restricted question from a verified native cut.
	// The host must opt in the installed seat; this is not a model connection.
	LocalChoice func(step int, previous []byte) (LocalChoice, error)
	// PortableLocalAnswer checks the exact, already verified input against its
	// completed state for whole-history carry. It does not admit a new input.
	PortableLocalAnswer func(step int, completed, input []byte) bool
	// Cells returns one value per net node, in the order of that frame's
	// View space.nodes or, if omitted, the declaration's node order.
	Cells func(state []byte) (map[string][]any, error)
	// Point optionally projects labelled levels for a space without a built-in map.
	Point func(state []byte, where, level string) (map[string]any, error)
	// BindSources binds an immutable snapshot of the local inputs to the rule.
	BindSources func(SourceInputs) (SourceRules, error)
	Prompt      func(step, until int, prev []byte) (string, error)
	Schema      func(step, until int) []byte
	Parse       func(step, until int, reply string) ([][]byte, error)
}

// Rule returns the native timeline rule for a new history. A previously
// shipped history uses the corresponding rule in Legacy instead.
func (w World) Rule() timeline.Rule {
	return timeline.Rule{
		Kind: w.ID + "-world", Steps: w.Steps,
		Initial: w.Initial, Advance: w.Advance, Change: w.Change,
	}
}
