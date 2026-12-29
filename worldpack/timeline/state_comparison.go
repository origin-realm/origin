package timeline

import (
	"bytes"
	"fmt"
	"math"
)

// StateWindow holds consecutive visible states beginning at physical step First.
// Each sample must contain at least one byte. A window with no samples is
// valid; represent missing spans as separate windows rather than placeholders.
type StateWindow struct {
	First  int
	States [][]byte
}

// StateDifference describes one maximal run of unequal states. From and Through
// are inclusive physical steps. FirstByte is the zero-based byte offset in the
// first differing sample (the shorter length for a strict prefix). RejoinedAt
// is the next equal step in the common span, or -1 if none was observed.
type StateDifference struct {
	From       int
	Through    int
	FirstByte  int
	RejoinedAt int
}

// StatePathComparison describes only the shared span of the input windows.
// From and Through are inclusive physical steps and are meaningful only when
// HasOverlap is true. EqualPrefix counts the equal steps at the start of that
// span, and DifferentSteps counts its unequal steps. Runs are chronological.
type StatePathComparison struct {
	HasOverlap     bool
	From           int
	Through        int
	EqualPrefix    int
	DifferentSteps int
	Runs           []StateDifference
}

// CompareStateWindows compares exact state bytes at matching physical steps.
// Empty or disjoint windows have no overlap. A negative origin, a last step
// beyond the largest int, or an empty sample is invalid, including outside the
// common span. The report does not contain state bytes.
func CompareStateWindows(left, right StateWindow) (StatePathComparison, error) {
	leftLast, err := left.checkedLastStep("left")
	if err != nil {
		return StatePathComparison{}, err
	}
	rightLast, err := right.checkedLastStep("right")
	if err != nil {
		return StatePathComparison{}, err
	}
	from, through := max(left.First, right.First), min(leftLast, rightLast)
	if from > through {
		return StatePathComparison{}, nil
	}

	result := StatePathComparison{HasOverlap: true, From: from, Through: through}
	leftStart, rightStart := from-left.First, from-right.First
	run := -1
	for offset, leftState := range left.States[leftStart : through-left.First+1] {
		step := from + offset
		rightState := right.States[rightStart+offset]
		if bytes.Equal(leftState, rightState) {
			if result.DifferentSteps == 0 {
				result.EqualPrefix++
			}
			if run >= 0 {
				result.Runs[run].RejoinedAt = step
				run = -1
			}
			continue
		}

		result.DifferentSteps++
		if run >= 0 {
			result.Runs[run].Through = step
			continue
		}
		result.Runs = append(result.Runs, StateDifference{
			From:       step,
			Through:    step,
			FirstByte:  firstDifferentStateByte(leftState, rightState),
			RejoinedAt: -1,
		})
		run = len(result.Runs) - 1
	}
	return result, nil
}

func (window StateWindow) checkedLastStep(side string) (int, error) {
	if window.First < 0 {
		return 0, fmt.Errorf("timeline: %s state window first step must be nonnegative", side)
	}
	lastOffset := len(window.States) - 1
	if lastOffset > math.MaxInt-window.First {
		return 0, fmt.Errorf("timeline: %s state window last step overflows int", side)
	}
	for offset, state := range window.States {
		if len(state) == 0 {
			return 0, fmt.Errorf("timeline: %s state window has an empty sample at step %d", side, window.First+offset)
		}
	}
	return window.First + lastOffset, nil
}

// firstDifferentStateByte is called only for unequal states.
func firstDifferentStateByte(left, right []byte) int {
	shared := min(len(left), len(right))
	for index := 0; index < shared; index++ {
		if left[index] != right[index] {
			return index
		}
	}
	return shared
}

// DirectStateComparison reports the original fork position and inherited
// prefix root, both complete captured heads and roots, and the comparison of
// their visible states. The fork root identifies the inherited parent prefix;
// the parent may have advanced since then.
type DirectStateComparison struct {
	ForkAt       int
	ForkDigest   string
	ParentHead   int
	ChildHead    int
	ParentDigest string
	ChildDigest  string
	States       StatePathComparison
}

// VerifyDirectStateChanges uses the same locked verification as VerifyDirectPair
// to capture a modern child and its named direct parent. It compares the complete
// shared span, from genesis through the smaller captured head, including the
// visible state at the fork. Only the last visible state at each step is compared,
// not the events that produced it. An error returns no evidence.
func (s *Session) VerifyDirectStateChanges(childDir, parentName string) (DirectStateComparison, error) {
	parent, child, err := s.verifyDirectHistories(childDir, parentName, 0)
	if err != nil {
		return DirectStateComparison{}, err
	}
	states, err := CompareStateWindows(StateWindow{States: parent.States}, StateWindow{States: child.history.States})
	if err != nil {
		return DirectStateComparison{}, err
	}
	return DirectStateComparison{
		ForkAt:       child.cut.Fork.At,
		ForkDigest:   child.cut.Fork.Parent,
		ParentHead:   len(parent.States) - 1,
		ChildHead:    len(child.history.States) - 1,
		ParentDigest: parent.Digest,
		ChildDigest:  child.history.Digest,
		States:       states,
	}, nil
}
