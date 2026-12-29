//origin:writer

package sensory

import (
	"fmt"

	"github.com/origin-realm/origin/worldpack/pack"
	rules "github.com/origin-realm/origin/worldpack/sensory"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// WriterProgram offers the standalone law, scoped writer and independent replay.
func WriterProgram() (pack.World, timeline.ScopedLaw) {
	world, law := writerProgramBase()
	return world, law.WithReplay(newReplay)
}

func writerProgramBase() (pack.World, timeline.ScopedLaw) {
	return writerWorld(), timeline.NewScopedLaw(advance)
}

type writerRun struct {
	run  *rules.CellRun
	last string
}

func (w *writerRun) advance(step int, previous []byte, prior state, answer *rules.ResidentAnswer) ([]byte, error) {
	if w.run == nil && step == 1 {
		run, err := startTrial(prior.Policy)
		if err != nil {
			return nil, err
		}
		w.run = run
	} else if w.run == nil || string(previous) != w.last {
		return nil, fmt.Errorf("sensory: native writer lost its predecessor at step %d", step)
	}

	raw, err := advanceTrial(w.run, step, prior, answer)
	if err == nil {
		w.last = string(raw)
	}
	return raw, err
}
