//origin:resident-intent

package catchment

import (
	"reflect"
	"slices"
	"sync"

	rules "github.com/origin-realm/origin/worldpack/catchment"
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// ResidentIntentProgram adds a command-local intent resolver to the same
// installed law and seat. The older constructors keep the standalone check.
func ResidentIntentProgram() (pack.World, timeline.ScopedLaw, pack.LocalDecisionSeat, pack.IntentLaw) {
	w, law, seat := LocalDecisionProgram()
	w.StepIntent = nil
	return w, law, seat, pack.IntentLaw{Ordinary: stepIntent, New: func() pack.IntentFunc {
		return new(intentWalk).stepIntent
	}}
}

type intentWalk struct {
	mu      sync.Mutex
	cursors [2]*intentCursor // most recently used first
}

type intentCursor struct {
	writer       *writerRun
	through      int
	config       rules.ExperimentConfig
	answers      []rules.ResidentAnswer
	intervention rules.Intervention
}

func (walk *intentWalk) stepIntent(step int, previous, raw []byte) (pack.StepIntent, error) {
	walk.mu.Lock()
	defer walk.mu.Unlock()
	intent, err := resolveStepIntent(step, previous, raw, walk.through)
	if err != nil {
		walk.cursors = [2]*intentCursor{}
		return intent, err
	}
	return intent, nil
}

func (walk *intentWalk) through(plan stepPlan, through int) (*writerRun, error) {
	if err := checkPrefixBound(through); err != nil {
		return nil, err
	}
	var next *intentCursor
	use := -1
	for i, cursor := range walk.cursors {
		if cursor != nil && cursor.matches(plan, through) && (use < 0 || cursor.through > next.through) {
			use, next = i, cursor
		}
	}
	if use < 0 {
		writer, err := plan.replay(through)
		if err != nil {
			return nil, err
		}
		next = &intentCursor{writer: writer}
	} else if err := plan.extendPrefix(next.writer, next.through, through); err != nil {
		return nil, err
	}
	// Only decoded, completed inputs form the next cursor. The input currently
	// under judgment is not part of the prefix, and the witness is not input.
	next.through, next.config = through, plan.config
	next.answers = answersThrough(plan.priorAnswers, through)
	next.intervention = plan.interventionThrough(through)
	if use != 0 {
		walk.cursors[1] = walk.cursors[0]
	}
	walk.cursors[0] = next
	return next.writer, nil
}

func (c intentCursor) matches(plan stepPlan, through int) bool {
	return c.writer != nil && c.through <= through && reflect.DeepEqual(c.config, plan.config) &&
		slices.Equal(c.answers, answersThrough(plan.priorAnswers, c.through)) &&
		c.intervention == plan.interventionThrough(c.through)
}

func answersThrough(answers []rules.ResidentAnswer, through int) []rules.ResidentAnswer {
	index := 0
	for index < len(answers) && answers[index].Step <= through {
		index++
	}
	return answers[:index]
}

func (plan stepPlan) interventionThrough(through int) rules.Intervention {
	if plan.intervention != nil && plan.intervention.Step <= through {
		return *plan.intervention
	}
	return rules.Intervention{}
}
