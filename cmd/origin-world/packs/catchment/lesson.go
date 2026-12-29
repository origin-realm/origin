package catchment

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/catchment"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const (
	lessonVersion  = "catchment-collect-lesson/v1"
	lessonForkKey  = "catchmentLesson"
	omitCollectKey = "omit_collect"
)

var (
	lessonRoot   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	lessonParent = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
)

type lessonChange struct {
	Lesson *lessonSource `json:"catchmentLesson"`
}

type lessonSource struct {
	Version string                  `json:"version"`
	Root    spec.Hash               `json:"source_root"`
	Genesis *timeline.GenesisChange `json:"genesis,omitempty"`
}

// EncodeLessonChange records the reproducible shape of an already verified
// donor. The native change independently replays that shape against its root;
// neither a supplied lesson nor a supplied list of actions can enter here.
func EncodeLessonChange(donor timeline.History) ([]byte, error) {
	if len(donor.States) != rules.MomentBudget+1 {
		return nil, errors.New("catchment: lesson donor must finish all 16 steps")
	}
	source := &lessonSource{Version: lessonVersion, Root: spec.Hash(donor.Digest)}
	step := 0
	for i, event := range donor.Events {
		switch {
		case i == 0 && event.Kind == "fork" && event.Step == 0:
			source.Genesis = &timeline.GenesisChange{Parent: event.Parent, Change: string(event.Payload)}
		case event.Kind == "step" && event.Step == step+1 && bytes.Equal(event.Payload, []byte("{}")):
			step++
		default:
			return nil, errors.New("catchment: lesson donor requires default steps and at most one ordinary step-zero change")
		}
	}
	if step != rules.MomentBudget || !source.valid() {
		return nil, errors.New("catchment: invalid native lesson source")
	}
	return json.Marshal(lessonChange{Lesson: source})
}

func (source *lessonSource) valid() bool {
	if source == nil || source.Version != lessonVersion || !lessonRoot.MatchString(string(source.Root)) {
		return false
	}
	genesis := source.Genesis
	return genesis == nil || lessonParent.MatchString(genesis.Parent) &&
		len(genesis.Change) <= 128 && writerWorld().AllowsFork(0, []byte(genesis.Change)) == nil
}

func decodeLessonChange(raw []byte) (*lessonSource, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields[lessonForkKey] == nil {
		return nil, nil
	}
	var record lessonChange
	if len(raw) > 768 || json.Unmarshal(raw, &record) != nil || !record.Lesson.valid() {
		return nil, errors.New("catchment: invalid native lesson record")
	}
	canonical, err := json.Marshal(record)
	if err != nil || !bytes.Equal(canonical, raw) {
		return nil, errors.New("catchment: native lesson record is not canonical")
	}
	return record.Lesson, nil
}

// RecordedLessonRoot reads the exact input shape after a successful native
// replay. It is for readback and portable history checks, not fork admission.
func RecordedLessonRoot(at int, raw []byte) string {
	record, err := readVerifiedLessonFork(timeline.Event{Kind: "fork", Step: at, Payload: raw})
	if err != nil || record == nil {
		return ""
	}
	return record.SourceDigest
}

func readVerifiedLessonFork(event timeline.Event) (*timeline.VerifiedFork, error) {
	if event.Kind != "fork" {
		return nil, nil
	}
	source, err := decodeLessonChange(event.Payload)
	if err != nil || source == nil {
		return nil, err
	}
	if event.Step != 0 {
		return nil, errors.New("catchment: native lesson record must be at step zero")
	}
	return &timeline.VerifiedFork{SourceDigest: string(source.Root), Portable: true}, nil
}

// parseOmitCollect reads a single public donor step, never witness data.
func parseOmitCollect(raw []byte) (int, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields[omitCollectKey] == nil {
		return 0, nil
	}
	var step int
	if err := exactObject(raw, map[string]any{omitCollectKey: &step}); err != nil || step < 1 || step > rules.MomentBudget {
		return 0, fmt.Errorf("catchment: omit_collect must be the only change, with one integer donor step from 1 to %d", rules.MomentBudget)
	}
	return step, nil
}

func (source *lessonSource) derive(config rules.ExperimentConfig) (rules.ExperimentConfig, error) {
	replay := new(replayRun)
	program := timeline.NewScopedSession(New().Rule(), nil, func() timeline.AdvanceFunc { return replay.advance })
	root, err := program.ReplayDefaultRoot(rules.MomentBudget, source.Genesis)
	if err != nil || root != source.Root {
		return rules.ExperimentConfig{}, errors.New("catchment: lesson donor does not replay to its native source root")
	}
	return replay.run.DeriveCollectLesson(config)
}
