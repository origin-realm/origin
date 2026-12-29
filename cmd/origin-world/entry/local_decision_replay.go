package entry

import (
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

type seatQuestion = func(int, []byte) (pack.LocalChoice, error)

func (p worldProgram) localQuestionReader(at int) (*timeline.Session, func() seatQuestion) {
	active, started := true, false
	var question seatQuestion
	ordinary := p.law.ReplayFactory()
	reader := scopedSession(p.world, nil, func() timeline.AdvanceFunc {
		if active {
			if started {
				// More than one replay cannot supply the ordinary question.
				question = nil
			} else {
				started = true
				replay, paired := p.replayQuestion(at)
				if replay != nil {
					question = paired
					return replay
				}
			}
		}
		return ordinary()
	})
	return reader, func() seatQuestion {
		// Later reads and InspectHandoff keep only the ordinary replay.
		active = false
		captured := question
		question = nil
		return captured
	}
}
