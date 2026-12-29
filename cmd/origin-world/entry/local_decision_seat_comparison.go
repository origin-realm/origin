package entry

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/worldpack/pack"
)

type localSeatComparisonChoice struct {
	Scope   string `json:"scope"`
	Take    string `json:"take"`
	Against string `json:"against"`
	Read    string `json:"read"`
	Prefer  string `json:"prefer"`
}

type localSeatComparisonGrant struct {
	Request map[string]any             `json:"request"`
	Reads   []pack.LocalComparisonRead `json:"reads"`
	Notice  string                     `json:"notice"`

	binding localSeatComparisonBinding
	scope   string
	reader  pack.LocalComparisonQuestion
}

type localSeatComparisonBinding struct {
	Version  string    `json:"version"`
	Mark     string    `json:"mark"`
	Seat     string    `json:"seat"`
	Prefix   string    `json:"prefix"`
	At       int       `json:"at"`
	ReadStep int       `json:"read_step"`
	Deadline time.Time `json:"deadline"`
}

type localSeatComparison struct {
	trial   *localSeatTrial
	grant   *localSeatComparisonGrant
	turn    string
	choice  localSeatComparisonChoice
	frame   []byte
	plan    []byte
	against json.RawMessage
}

type localSeatComparisonResult struct {
	ForTurn string          `json:"for_turn"`
	Status  string          `json:"status"`
	Read    string          `json:"read,omitempty"`
	Prefer  string          `json:"prefer,omitempty"`
	Actual  json.RawMessage `json:"actual_value,omitempty"`
	Trial   json.RawMessage `json:"trial_value,omitempty"`
	Result  string          `json:"result,omitempty"`
}

func newLocalSeatComparisonGrant(trial *localSeatTrial, mark, seat, prefix, turn string, at int, deadline time.Time) *localSeatComparisonGrant {
	if trial == nil || trial.offered.RecordBound == nil {
		return nil
	}
	reader, ok := trial.offered.Question.(pack.LocalComparisonQuestion)
	if !ok {
		return nil
	}
	reads := reader.LocalComparisonReads()
	if len(reads) == 0 {
		return nil
	}
	binding := localSeatComparisonBinding{"decision-seat-comparison/v1", mark, seat, prefix, at, at + 2, deadline.UTC()}
	raw, err := json.Marshal(binding)
	if err != nil {
		return nil
	}
	scope := string(spec.DigestOf(raw))
	return &localSeatComparisonGrant{
		Request: map[string]any{"turn": turn, "compare": localSeatComparisonChoice{
			Scope: scope, Take: "the option answered for this question", Against: "the other option for this question", Read: "select a field from reads", Prefer: "select prefer from this option",
		}},
		Reads: reads, Notice: "take is the only real answer for this turn; against uses the same trial opportunity. Lock both options and the reading method first; the comparison is returned only with the next authorized live question.",
		binding: binding, scope: scope, reader: reader,
	}
}

func (grant *localSeatComparisonGrant) prepare(ctx context.Context, trial *localSeatTrial, turn string, answer localSeatAnswer) (*localSeatComparison, []byte, error) {
	choice := *answer.comparison
	if choice.Scope != grant.scope || choice.Take == choice.Against ||
		!slices.ContainsFunc(grant.Reads, func(read pack.LocalComparisonRead) bool {
			return read.Field == choice.Read && slices.Contains(read.Prefer, choice.Prefer)
		}) {
		return nil, nil, bad("A comparison accepts only two different options for this question and an authorized reading method; nothing was written to the real ledger")
	}
	take, err := localSeatChoiceReply(choice.Take)
	if err != nil {
		return nil, nil, err
	}
	if _, err := trial.offered.Record(take); err != nil {
		return nil, nil, err
	}

	// Persist the exact line as bytes, not RawMessage (which JSON encoding
	// would compact). The native answer will carry the digest of these bytes.
	plan, err := json.Marshal(struct {
		Binding localSeatComparisonBinding `json:"binding"`
		Choice  localSeatComparisonChoice  `json:"choice"`
		Frame   []byte                     `json:"frame"`
	}{grant.binding, choice, answer.frame})
	if err != nil {
		return nil, nil, err
	}
	against, err := trial.projectClaimed(ctx, choice.Against, plan)
	if err != nil {
		return nil, nil, err
	}
	return &localSeatComparison{trial, grant, turn, choice, answer.frame, plan, against}, take, nil
}

func (comparison *localSeatComparison) confirmed(event []byte) bool {
	var envelope map[string]pack.NativeChoiceAnswer
	if json.Unmarshal(event, &envelope) != nil || len(envelope) != 1 {
		return false
	}
	answer := envelope[pack.LocalAnswerKey]
	return answer.Step == comparison.grant.binding.At+1 && answer.Choice == comparison.choice.Take &&
		answer.ReplyDigest == spec.DigestOf(comparison.frame) && comparison.trial.sameComparisonClaim(comparison.plan)
}

func (comparison *localSeatComparison) result(next []byte) *localSeatComparisonResult {
	if comparison == nil {
		return nil
	}
	result := &localSeatComparisonResult{ForTurn: comparison.turn, Status: "unavailable"}
	if !comparison.trial.sameComparisonClaim(comparison.plan) ||
		!comparison.trial.offered.Trial.Valid(comparison.choice.Take, next) {
		return result
	}
	actual, aOK := comparison.grant.reader.LocalComparisonValue(comparison.choice.Read, next)
	other, bOK := comparison.grant.reader.LocalComparisonValue(comparison.choice.Read, comparison.against)
	if !(aOK && bOK) {
		return result
	}
	order, ok := compareLocalSeatValues(comparison.choice.Prefer, actual, other)
	if !ok {
		return result
	}
	outcome := "tie"
	if order > 0 {
		outcome = "take"
	} else if order < 0 {
		outcome = "against"
	}
	return &localSeatComparisonResult{comparison.turn, "compared", comparison.choice.Read,
		comparison.choice.Prefer, actual, other, outcome}
}

func compareLocalSeatValues(prefer string, actual, other json.RawMessage) (int, bool) {
	switch prefer {
	case "max", "min":
		a, errA := strconv.ParseInt(string(actual), 10, 64)
		b, errB := strconv.ParseInt(string(other), 10, 64)
		if errA != nil || errB != nil {
			return 0, false
		}
		if prefer == "min" {
			return cmp.Compare(b, a), true
		}
		return cmp.Compare(a, b), true
	case "granted", "denied":
		target, _ := json.Marshal(prefer)
		score := func(raw json.RawMessage) (int, bool) {
			if bytes.Equal(raw, target) {
				return 1, true
			}
			return 0, bytes.Equal(raw, []byte(`"granted"`)) || bytes.Equal(raw, []byte(`"denied"`))
		}
		a, aOK := score(actual)
		b, bOK := score(other)
		return cmp.Compare(a, b), aOK && bOK
	}
	return 0, false
}
