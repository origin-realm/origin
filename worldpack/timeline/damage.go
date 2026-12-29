package timeline

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
)

// describeDamage is only a read-only diagnostic. A replayable prefix does not
// authorize accepting or changing the file after its committed bytes differ.
func (s *Session) describeDamage(dir string, c cut, raw []byte, visiting map[string]bool, cause error) error {
	if s.legacyV1 || !errors.Is(cause, errCommittedJournal) || c.Position == 0 {
		return cause
	}
	_, hosted, err := s.rule.prepare()
	if err != nil {
		return cause
	}

	var ends []int
	offset := 0
	for record := 1; record <= c.Position; record++ {
		next := bytes.IndexByte(raw[offset:], '\n')
		if next < 0 {
			break
		}
		offset += next + 1
		if (record-1)%deedsPerMoment == 0 {
			ends = append(ends, offset)
		}
	}
	bad := sort.Search(len(ends), func(command int) bool {
		_, _, err := replayJournal(raw[:ends[command]], s.rule, hosted)
		return err != nil
	})
	if bad == 0 {
		return fmt.Errorf("timeline: genesis (step 0, native record 1): %w", cause)
	}
	position := 1 + bad*deedsPerMoment
	if position > c.Position {
		// The journal itself still replays byte for byte. The cut does not
		// identify any particular damaged command (e.g. an altered root).
		return cause
	}
	step, ok := s.stepAtPosition(dir, c, position, visiting)
	if !ok {
		return fmt.Errorf("timeline: native records %d–%d: %w", position-deedsPerMoment+1, position, cause)
	}
	return fmt.Errorf("timeline: step %d (native records %d–%d): %w", step, position-deedsPerMoment+1, position, cause)
}

// position is the last record of the affected command. A branch action
// consumes a native moment but does not advance physical time.
func (s *Session) stepAtPosition(dir string, c cut, position int, visiting map[string]bool) (int, bool) {
	moment := (position - 1) / deedsPerMoment
	if c.Fork == nil {
		return moment, true
	}
	if !s.rule.modern() {
		if moment > c.Fork.At {
			moment--
		}
		return moment, true
	}
	if position > c.Fork.SourcePosition {
		return c.Fork.At + (position-c.Fork.SourcePosition)/deedsPerMoment - 1, true
	}
	parent, err := s.verifiedParent(dir, *c.Fork, visiting, false)
	if err != nil {
		return 0, false
	}
	index := sort.Search(len(parent.history.Events), func(i int) bool {
		return parent.history.Events[i].Position >= position
	})
	if index < len(parent.history.Events) && parent.history.Events[index].Position == position {
		return parent.history.Events[index].Step, true
	}
	return 0, false
}
