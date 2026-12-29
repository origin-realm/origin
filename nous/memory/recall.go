package memory

import (
	"encoding/json"
	"fmt"
)

const (
	MaxRecallFrames   = 16
	MaxRecallChannels = 32
	// MaxRecallCells keeps even all four pairs of values for each pair of
	// cells below the legacy Predicate's capacity, avoiding eviction scans.
	MaxRecallCells   = 45
	MaxRecallHistory = 256
	// For a fixed window, cue count is cells*(frames+1)*(frames+2)/6.
	maxRecallCues = MaxRecallCells * (MaxRecallFrames + 1) * (MaxRecallFrames + 2) / 6
)

// Experience is one encounter for a single resident. Its anonymous frames
// run oldest to newest; nil Harmful means no outcome was witnessed.
type Experience struct {
	Window  [][]bool `json:"window"`
	Harmful *bool    `json:"harmful"`
}

// RecallView exposes both judgments and the available firsthand evidence.
// Each evidence pair is ordered oldest to newest. OtherConflict is the
// latest distinct window with the same ordered outcomes as Conflict.
type RecallView struct {
	Adaptive      Advice       `json:"adaptive"`
	Legacy        Advice       `json:"legacy"`
	Recent        []Experience `json:"recent"`
	Conflict      []Experience `json:"conflict"`
	OtherConflict []Experience `json:"other_conflict"`
}

// MarshalJSON gives the nested judgments lowercase keys without changing the
// encoding of Advice in existing callers.
func (v RecallView) MarshalJSON() ([]byte, error) {
	type view RecallView
	type advice struct {
		Risk     float64 `json:"risk"`
		Harmful  bool    `json:"harmful"`
		Decisive bool    `json:"decisive"`
		Probe    bool    `json:"probe"`
	}
	return json.Marshal(struct {
		view
		Adaptive advice `json:"adaptive"`
		Legacy   advice `json:"legacy"`
	}{view(v), advice(v.Adaptive), advice(v.Legacy)})
}

// Recall projects a resident's encounter history for a current window. It
// neither records the question nor retains any of the caller's slices.
// For repeated projections, reuse a Timeline instead of rebuilding it.
func Recall(history []Experience, window [][]bool) (RecallView, error) {
	if len(history) > MaxRecallHistory {
		return RecallView{}, fmt.Errorf("recall history has %d encounters; maximum is %d", len(history), MaxRecallHistory)
	}
	current, shape, err := encodeRecallWindow(window)
	if err != nil {
		return RecallView{}, err
	}
	timeline := Timeline{shape: shape}
	for i, experience := range history {
		if err := timeline.Append(experience); err != nil {
			return RecallView{}, fmt.Errorf("recall encounter %d: %w", i+1, err)
		}
	}
	return timeline.view(current, shape), nil
}

// Timeline is an in-memory projection of one resident's encounters. Its zero
// value is ready to use. It should not be persisted or shared between residents.
// Callers must serialize Append with other calls.
type Timeline struct {
	shape   recallShape
	count   int
	learner Adaptive
	legacy  *Recollection

	latest, preceding *recallWitness
	outcomes          map[recallWindow]*recallPair
}

// NewTimeline creates an empty projection.
func NewTimeline() *Timeline { return &Timeline{} }

// Append records one encounter. Only an actual outcome teaches the models or
// becomes visible as evidence. The first encounter fixes the window shape.
// An invalid encounter is not recorded.
func (t *Timeline) Append(experience Experience) error {
	if t.count >= MaxRecallHistory {
		return fmt.Errorf("recall history maximum of %d encounters reached", MaxRecallHistory)
	}
	window, shape, err := t.checkWindow(experience.Window)
	if err != nil {
		return err
	}
	t.shape = shape
	t.count++
	if t.legacy == nil {
		t.legacy = NewRecollection()
	}
	t.legacy.Behold()
	if experience.Harmful == nil {
		return nil
	}

	harmful := *experience.Harmful
	var cues [maxRecallCues]bool
	var features [MaxRecallCells]Feature
	t.learner.Witness(window.appendCues(shape, cues[:0]), harmful)
	t.legacy.witnessEncounter(window.appendLegacyFeatures(shape, features[:0]), harmful)
	t.record(window, harmful)
	return nil
}

// View reads the current judgment. Each returned window and outcome belongs
// to the caller, even when an encounter appears in more than one evidence set.
func (t *Timeline) View(window [][]bool) (RecallView, error) {
	current, shape, err := t.checkWindow(window)
	if err != nil {
		return RecallView{}, err
	}
	return t.view(current, shape), nil
}

func (t *Timeline) checkWindow(window [][]bool) (recallWindow, recallShape, error) {
	encoded, shape, err := encodeRecallWindow(window)
	if err != nil {
		return encoded, shape, err
	}
	if t.shape.frames != 0 && t.shape != shape {
		return encoded, shape, fmt.Errorf("recall window has shape %dx%d; expected %dx%d",
			shape.frames, shape.channels, t.shape.frames, t.shape.channels)
	}
	return encoded, shape, nil
}

func (t *Timeline) view(window recallWindow, shape recallShape) RecallView {
	legacy := Advice{Risk: 0.5}
	// The old Verdict is read-only and does not consult age. Append applies
	// the encounter's Behold before any Falsified/Succeed/Witness.
	if t.legacy != nil {
		var features [MaxRecallCells]Feature
		harmful, decisive := t.legacy.Verdict(window.appendLegacyFeatures(shape, features[:0]))
		if decisive {
			legacy = Advice{Harmful: harmful, Decisive: true}
			if harmful {
				legacy.Risk = 1
			}
		}
	}
	current := t.outcomes[window]
	var cues [maxRecallCues]bool
	return RecallView{
		Adaptive:      t.learner.Predict(window.appendCues(shape, cues[:0])),
		Legacy:        legacy,
		Recent:        recallExperiences(shape, t.preceding, t.latest),
		Conflict:      current.conflict(shape),
		OtherConflict: t.otherConflict(current).conflict(shape),
	}
}

type recallShape struct{ frames, channels int }
type recallWindow [MaxRecallFrames]uint32

func encodeRecallWindow(window [][]bool) (recallWindow, recallShape, error) {
	var encoded recallWindow
	if len(window) == 0 || len(window) > MaxRecallFrames {
		return encoded, recallShape{}, fmt.Errorf("recall window must have 1–%d frames", MaxRecallFrames)
	}
	channels := len(window[0])
	if channels == 0 || channels > MaxRecallChannels {
		return encoded, recallShape{}, fmt.Errorf("recall frame must have 1–%d channels", MaxRecallChannels)
	}
	if len(window)*channels > MaxRecallCells {
		return encoded, recallShape{}, fmt.Errorf("recall window exceeds %d cells", MaxRecallCells)
	}
	for i, frame := range window {
		if len(frame) != channels {
			return encoded, recallShape{}, fmt.Errorf("recall frame %d has %d channels; expected %d", i+1, len(frame), channels)
		}
		for channel, set := range frame {
			if set {
				encoded[i] |= uint32(1) << channel
			}
		}
	}
	return encoded, recallShape{frames: len(window), channels: channels}, nil
}

// For every contiguous frame range and channel, include every nonconstant
// count threshold. The ordering is range start, range end, channel, threshold.
func (w recallWindow) appendCues(shape recallShape, out []bool) []bool {
	frames := shape.frames
	for first := range frames {
		var counts [MaxRecallChannels]int
		for last := first; last < frames; last++ {
			for channel := range shape.channels {
				counts[channel] += int((w[last] >> channel) & 1)
				for threshold := 1; threshold <= last-first+1; threshold++ {
					out = append(out, counts[channel] >= threshold)
				}
			}
		}
	}
	return out
}

func (w recallWindow) appendLegacyFeatures(shape recallShape, out []Feature) []Feature {
	for lag := range shape.frames {
		frame := w[shape.frames-1-lag]
		for channel := range shape.channels {
			out = append(out, Feature(2*(lag*shape.channels+channel)+int((frame>>channel)&1)))
		}
	}
	return out
}

type recallWitness struct {
	window  recallWindow
	harmful bool
	order   int
}

type recallPair struct {
	safe, harmful *recallWitness
}

func (t *Timeline) record(window recallWindow, harmful bool) {
	witness := &recallWitness{window: window, harmful: harmful, order: t.count}
	t.preceding, t.latest = t.latest, witness
	if t.outcomes == nil {
		t.outcomes = make(map[recallWindow]*recallPair)
	}
	pair := t.outcomes[window]
	if pair == nil {
		pair = &recallPair{}
		t.outcomes[window] = pair
	}
	if harmful {
		pair.harmful = witness
	} else {
		pair.safe = witness
	}
}

func (t *Timeline) otherConflict(current *recallPair) *recallPair {
	witness := current.latestConflictOutcome()
	if witness == nil {
		return nil
	}
	// The index contains only the two latest opposing outcomes per window.
	// Each encounter order is unique, so map iteration cannot break a tie.
	var best *recallPair
	latest := 0
	for _, candidate := range t.outcomes {
		if candidate == current {
			continue
		}
		outcome := candidate.latestConflictOutcome()
		if outcome != nil && outcome.harmful == witness.harmful && outcome.order > latest {
			best, latest = candidate, outcome.order
		}
	}
	return best
}

func (p *recallPair) latestConflictOutcome() *recallWitness {
	if p == nil || p.safe == nil || p.harmful == nil {
		return nil
	}
	if p.safe.order > p.harmful.order {
		return p.safe
	}
	return p.harmful
}

func (p *recallPair) conflict(shape recallShape) []Experience {
	if p == nil || p.safe == nil || p.harmful == nil {
		return []Experience{}
	}
	return recallExperiences(shape, p.safe, p.harmful)
}

func recallExperiences(shape recallShape, first, second *recallWitness) []Experience {
	if first != nil && second != nil && first.order > second.order {
		first, second = second, first
	}
	out := make([]Experience, 0, 2)
	for _, witness := range []*recallWitness{first, second} {
		if witness == nil {
			continue
		}
		window := make([][]bool, shape.frames)
		for i := range window {
			window[i] = make([]bool, shape.channels)
			for channel := range window[i] {
				window[i][channel] = (witness.window[i]>>channel)&1 != 0
			}
		}
		harmful := witness.harmful
		out = append(out, Experience{Window: window, Harmful: &harmful})
	}
	return out
}
