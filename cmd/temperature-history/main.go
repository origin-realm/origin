package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"

	"github.com/origin-realm/origin/worldpack/timeline"
)

const usage = `usage:
  temperature-history record HISTORY METHOD ROWS COLS MONTH AREAS.csv REFERENCE.csv LABEL_A A.csv LABEL_B B.csv
  temperature-history reweight ORIGINAL CHILD METHOD
  temperature-history replay ORIGINAL
  temperature-history replay CHILD PARENT_NAME

METHOD: equal-bands or area`

type outcome struct {
	Step      int      `json:"step"`
	Root      string   `json:"history_root"`
	Weighting string   `json:"weighting"`
	Decision  decision `json:"decision"`
}

type report struct {
	Evidence   *evidence `json:"evidence"`
	Primary    outcome   `json:"original"`
	Alternate  *outcome  `json:"alternative,omitempty"`
	ForkStep   int       `json:"fork_step,omitempty"`
	ForkPrefix string    `json:"common_prefix_root,omitempty"`
	Change     string    `json:"choice_change,omitempty"`
}

func main() {
	result, err := run(os.Args[1:])
	if err == nil {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		err = encoder.Encode(result)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) (report, error) {
	if len(args) == 0 {
		return report{}, errors.New(usage)
	}
	world := researchWorld()
	session := timeline.NewSession(world.Rule())
	switch args[0] {
	case "record":
		if len(args) == 12 {
			return record(session, args[1:])
		}
	case "reweight":
		if len(args) == 4 {
			return reweight(session, args[1], args[2], args[3])
		}
	case "replay":
		switch len(args) {
		case 2:
			history, err := session.Verify(args[1])
			if err != nil {
				return report{}, fmt.Errorf("verify original: %w", err)
			}
			return originalReport(history)
		case 3:
			return replayPair(session, args[1], args[2])
		}
	}
	return report{}, errors.New(usage)
}

func record(session *timeline.Session, args []string) (report, error) {
	dir, weighting := args[0], args[1]
	if err := checkWeighting(weighting); err != nil {
		return report{}, err
	}
	dimensions := [3]int{}
	for i, field := range []string{"rows", "cols", "month"} {
		value, err := strconv.Atoi(args[i+2])
		if err != nil {
			return report{}, fmt.Errorf("invalid %s: %w", field, err)
		}
		dimensions[i] = value
	}
	e := evidence{
		Rows: dimensions[0], Cols: dimensions[1], Month: dimensions[2],
		A: source{Label: args[7]}, B: source{Label: args[9]},
	}
	if err := e.checkSetup(); err != nil {
		return report{}, err
	}
	if err := measure(&e, args[5], args[6], args[8], args[10]); err != nil {
		return report{}, err
	}
	if err := e.validate(); err != nil {
		return report{}, err
	}
	payload, err := json.Marshal(studyState{Weighting: weighting, Evidence: &e})
	if err != nil {
		return report{}, err
	}

	// Refuse to replace or append to any existing destination, including
	// another process's reservation of the same name.
	if err := os.Mkdir(dir, 0o755); err != nil {
		return report{}, fmt.Errorf("reserve new history: %w", err)
	}
	history, err := session.RunWithExpectedRoot(dir, decisionStep, "", timeline.Options{
		Before: func(step int, _ []byte) ([]byte, error) {
			if step == evidenceStep {
				return payload, nil
			}
			return nil, nil
		},
	})
	if err != nil {
		return report{}, fmt.Errorf("record new history %q: %w", dir, err)
	}
	return originalReport(history)
}

func reweight(session *timeline.Session, parent, child, weighting string) (report, error) {
	request, err := json.Marshal(edit{Weighting: weighting})
	if err != nil {
		return report{}, err
	}
	if err := researchWorld().AllowsFork(evidenceStep, request); err != nil {
		return report{}, fmt.Errorf("invalid weighting edit: %w", err)
	}
	history, prefix, err := session.VerifyPrefix(parent, evidenceStep)
	if err != nil {
		return report{}, fmt.Errorf("verify source measurements: %w", err)
	}
	original, err := originalReport(history)
	if err != nil {
		return report{}, err
	}
	if weighting == original.Primary.Weighting {
		return report{}, errors.New("choose the other weighting to create an alternative")
	}
	_, err = session.BranchRunWithExpectedHead(parent, child, evidenceStep, decisionStep, prefix, history.Digest, request, timeline.Options{})
	if err != nil {
		return report{}, fmt.Errorf("write alternative history %q: %w", child, err)
	}
	return replayPair(session, child, filepath.Base(parent))
}

func originalReport(history timeline.History) (report, error) {
	if history.ForkAt != -1 || len(history.States) != decisionStep+1 {
		return report{}, errors.New("an original history must reach the decision without a fork")
	}
	state, original, err := decisionAt(history.States[decisionStep], history.Digest)
	if err != nil {
		return report{}, err
	}
	return report{Evidence: state.Evidence, Primary: original}, nil
}

func replayPair(session *timeline.Session, child, parentName string) (report, error) {
	pair, err := session.VerifyDirectPair(child, parentName, decisionStep)
	if err != nil {
		return report{}, fmt.Errorf("verify the two history directories: %w", err)
	}
	if pair.ForkAt != evidenceStep {
		return report{}, errors.New("not a weighting fork at the measurement boundary")
	}
	before, original, err := decisionAt(pair.Parent.State, pair.Parent.Digest)
	if err != nil {
		return report{}, err
	}
	after, alternative, err := decisionAt(pair.Child.State, pair.Child.Digest)
	if err != nil {
		return report{}, err
	}
	if before.Weighting == after.Weighting || !reflect.DeepEqual(before.Evidence, after.Evidence) {
		return report{}, errors.New("the pair must change the weighting and keep the measured evidence fixed")
	}

	change := "unchanged"
	a, b := original.Decision.Winner, alternative.Decision.Winner
	switch {
	case a == b:
	case a == "tie" || b == "tie":
		change = "tie_changed"
	default:
		change = "winner_reversed"
	}
	return report{
		Evidence: before.Evidence, Primary: original, Alternate: &alternative,
		ForkStep: pair.ForkAt, ForkPrefix: pair.ForkDigest, Change: change,
	}, nil
}

func decisionAt(raw []byte, root string) (studyState, outcome, error) {
	state, err := decode[studyState](raw)
	if err != nil {
		return state, outcome{}, err
	}
	if state.Evidence == nil || state.Decision == nil {
		return state, outcome{}, errors.New("no committed decision; the preference is unknown")
	}
	return state, outcome{
		Step: decisionStep, Root: root, Weighting: state.Weighting, Decision: *state.Decision,
	}, nil
}
