package main

import "github.com/origin-realm/origin/nous/memory"

// walkerEpochStudy is only present in version 3. It keeps exact-depth
// outcomes so a coarse cue cannot supply a contradiction.
type walkerEpochStudy struct {
	recollection *memory.Recollection
	outcomes     map[int]walkerEpochOutcome
	conflict     *walkerEpochConflict
}

type walkerEpochOutcome struct {
	refused   bool
	revisited bool // At least one committed wait after a refusal at this depth.
	triggered bool // This depth already opened a conflict in this epoch.
	checked   bool // The conflict check of this refusal did not grant a crossing.
}

type walkerEpochConflict struct {
	age        int
	refusals   map[int]bool // Older refused depth -> ready for a single check.
	checkSpent bool
}

func newWalkerEpochStudy() *walkerEpochStudy {
	return &walkerEpochStudy{
		recollection: memory.NewRecollection(),
		outcomes:     make(map[int]walkerEpochOutcome),
	}
}

func (s *walkerEpochStudy) waited(depth int) {
	evidence := s.outcomes[depth]
	if evidence.refused {
		evidence.revisited = true
		s.outcomes[depth] = evidence
	}
	conflict := s.conflict
	if conflict == nil || conflict.checkSpent || s.recollection.Age() <= conflict.age {
		return
	}
	if _, eligible := conflict.refusals[depth]; eligible {
		conflict.refusals[depth] = true
	}
}

func (s *walkerEpochStudy) canProbe(depth int) bool {
	return s.conflict != nil && !s.conflict.checkSpent && s.conflict.refusals[depth]
}

// witness consumes a conflict check only at the adjudication boundary.
// A new contradiction can license one check of older, observable evidence.
// Only a granted check of an older refusal opens a new epoch.
func (s *walkerEpochStudy) witness(sight walkerSight, refused, check bool) (rotated bool) {
	depth := sight.Depth
	features := sight.features()
	evidence, observed := s.outcomes[depth]
	contrary := observed && evidence.refused != refused
	if check && contrary && !refused {
		s.recollection.Succeed()
		clear(s.outcomes)
		s.conflict = nil
		evidence = walkerEpochOutcome{}
		rotated = true
	} else {
		if s.conflict != nil {
			delete(s.conflict.refusals, depth) // A new ruling is not older evidence.
			s.conflict.checkSpent = s.conflict.checkSpent || check
		}
		if check {
			evidence.checked = true
		} else if contrary && !evidence.triggered && (s.conflict == nil || s.conflict.checkSpent || len(s.conflict.refusals) == 0) {
			mature := s.recollection.Falsified(features, refused)
			if mature || refused {
				evidence.triggered = true
				s.conflict = &walkerEpochConflict{age: s.recollection.Age(), refusals: make(map[int]bool)}
				for priorDepth, prior := range s.outcomes {
					if priorDepth != depth && prior.refused && !prior.checked {
						s.conflict.refusals[priorDepth] = mature && prior.revisited
					}
				}
			}
		}
	}
	if !refused {
		evidence.revisited = false
		evidence.checked = false
	}
	evidence.refused = refused
	s.recollection.Witness(features, refused)
	s.outcomes[depth] = evidence
	return rotated
}
