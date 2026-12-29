package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const (
	ruleFuturesHistories = "histories"
	ruleFuturesOriginal  = "main"
	ruleFuturesChanged   = "changed"
)

type ruleFuturesEvidence struct {
	At, Position                  int
	Prefix                        string
	Fork                          timeline.Event
	OriginalLaw, ChangedLaw       string
	OriginalHead, ChangedHead     int
	OriginalDigest, ChangedDigest string
	OriginalViews, ChangedViews   map[int]map[string]any
}

// runRuleFutures writes only the native histories inside the caller's new,
// private output directory. The caller separately binds the two trusted laws
// and carries those exact source snapshots alongside the histories.
func runRuleFutures(ctx context.Context, out string, host taskHost, at, until int) (ruleFuturesEvidence, error) {
	if at < 0 || at >= until || until > taskMaxSteps {
		return ruleFuturesEvidence{}, entry.Invalid("Rule futures needs a cut and a later target within the task-v1 step limit")
	}
	session, err := newRuleFuturesSession(host)
	if err != nil {
		return ruleFuturesEvidence{}, err
	}
	if err := ctx.Err(); err != nil {
		return ruleFuturesEvidence{}, err
	}
	if err := timeline.CheckPortableDirectory(out); err != nil {
		return ruleFuturesEvidence{}, err
	}
	root := filepath.Join(out, ruleFuturesHistories)
	if err := os.Mkdir(root, 0700); err != nil {
		return ruleFuturesEvidence{}, fmt.Errorf("Reserve fresh rule-futures histories: %w", err)
	}

	book := filepath.Join(root, host.laws[0].id)
	originalDir, changedDir := filepath.Join(book, ruleFuturesOriginal), filepath.Join(book, ruleFuturesChanged)
	opts := ruleFuturesTickOptions(ctx, host)
	_, err = session.RunWithExpectedRoot(originalDir, at, "", opts)
	if err != nil && !onlyRuleFuturesDone(err) {
		return ruleFuturesEvidence{}, fmt.Errorf("Run original law to the cut: %w", err)
	}
	// No parents are authorized: require an unbranched portable history.
	// Unlike the old carry capture, lineage also admits committed genesis.
	cuts, err := session.CaptureLineage(originalDir)
	if err != nil {
		return ruleFuturesEvidence{}, fmt.Errorf("Verify the fresh original cut: %w", err)
	}
	head, prefix := cuts[0].Head()
	if head != at {
		return ruleFuturesEvidence{}, entry.Invalid(fmt.Sprintf("Original law ended at step %d before the requested cut at step %d", head, at))
	}
	if err := ctx.Err(); err != nil {
		return ruleFuturesEvidence{}, err
	}

	// The exact verified cut is both the prefix and current head: nothing from
	// either future has run yet. BranchRun commits the new law before ticking.
	change := ruleFuturesChangeInput(host.laws[1].id)
	changed, err := session.BranchRunWithExpectedHead(originalDir, changedDir, at, until, prefix, prefix, change, opts)
	if err != nil && !onlyRuleFuturesDone(err) {
		return ruleFuturesEvidence{}, fmt.Errorf("Commit and run the revised law: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return ruleFuturesEvidence{}, err
	}
	original, err := session.RunWithExpectedRoot(originalDir, until, prefix, opts)
	if err != nil && !onlyRuleFuturesDone(err) {
		return ruleFuturesEvidence{}, fmt.Errorf("Continue the original law: %w", err)
	}

	// Reopen from the portable layout with an independent reader. Do not use
	// snapshots emitted by the writer as evidence of verification.
	evidence, err := verifyRuleFutures(ctx, out, host, at)
	if err != nil {
		return ruleFuturesEvidence{}, err
	}
	if evidence.Prefix != prefix || evidence.OriginalDigest != original.Digest || evidence.ChangedDigest != changed.Digest {
		return ruleFuturesEvidence{}, timeline.ErrRootChanged
	}
	return evidence, nil
}

// verifyRuleFutures checks both complete books and their exact native edge.
// at = -1 discovers the actual edge rather than claiming it matches a plan.
// No rule is opened from the bundle unless the caller explicitly bound it.
func verifyRuleFutures(ctx context.Context, dir string, host taskHost, at int) (ruleFuturesEvidence, error) {
	if at < -1 || at > taskMaxSteps {
		return ruleFuturesEvidence{}, entry.Invalid("Expected cut is outside the task-v1 step range")
	}
	session, err := newRuleFuturesSession(host)
	if err != nil {
		return ruleFuturesEvidence{}, err
	}
	if err := ctx.Err(); err != nil {
		return ruleFuturesEvidence{}, err
	}
	if err := timeline.CheckPortableDirectory(dir); err != nil {
		return ruleFuturesEvidence{}, err
	}
	originalLaw, changedLaw := host.laws[0].id, host.laws[1].id
	book := filepath.Join(dir, ruleFuturesHistories, originalLaw)
	// The recorded sibling is checked against the fixed authorized names
	// before opening a parent. The parent is returned at its full head.
	captures, err := session.CaptureLineageWithParentHead(filepath.Join(book, ruleFuturesChanged), ruleFuturesOriginal, ruleFuturesOriginal)
	if err != nil {
		return ruleFuturesEvidence{}, fmt.Errorf("Verify the native rule-futures pair: %w", err)
	}
	changed, original := captures[0].History(), captures[1].History()
	fork, err := checkRuleFuturesEvents(changed, ruleFuturesChangeInput(changedLaw))
	if err != nil {
		return ruleFuturesEvidence{}, err
	}
	if _, err := checkRuleFuturesEvents(original, nil); err != nil {
		return ruleFuturesEvidence{}, err
	}
	if fork.Kind != "fork" || fork.Parent != ruleFuturesOriginal || fork.Step != changed.ForkAt {
		return ruleFuturesEvidence{}, entry.Invalid("The revised history is missing the selected native law change")
	}
	if at >= 0 && fork.Step != at {
		return ruleFuturesEvidence{}, entry.Invalid(fmt.Sprintf("Native law change occurred at step %d, not the expected step %d", fork.Step, at))
	}

	prefix, err := captures[1].PrefixDigest(fork.Step)
	if err != nil {
		return ruleFuturesEvidence{}, err
	}
	// Genesis is position 1. The verified parent is unbranched, so its
	// event at index step-1 marks that physical step's last native record.
	position := 1
	if fork.Step > 0 {
		position = original.Events[fork.Step-1].Position
	}
	if fork.Digest != prefix || fork.Position <= position {
		return ruleFuturesEvidence{}, entry.Invalid("The native change does not follow the exact verified original cut")
	}
	originalViews, err := ruleFuturesViews(ctx, host, original, fork.Step, originalLaw)
	if err != nil {
		return ruleFuturesEvidence{}, err
	}
	changedViews, err := ruleFuturesViews(ctx, host, changed, fork.Step, changedLaw)
	if err != nil {
		return ruleFuturesEvidence{}, err
	}
	return ruleFuturesEvidence{
		At: fork.Step, Position: position, Prefix: prefix, Fork: fork,
		OriginalLaw: originalLaw, ChangedLaw: changedLaw,
		OriginalHead: len(original.States) - 1, ChangedHead: len(changed.States) - 1,
		OriginalDigest: original.Digest, ChangedDigest: changed.Digest,
		OriginalViews: originalViews, ChangedViews: changedViews,
	}, nil
}

func newRuleFuturesSession(host taskHost) (*timeline.Session, error) {
	if len(host.laws) != 2 || host.laws[0].program == nil || host.laws[1].program == nil || host.laws[0].id == host.laws[1].id {
		return nil, entry.Invalid("Rule futures requires two distinct, explicitly selected local task-v1 laws")
	}
	// Use the same native World binding as ordinary trusted task commands.
	world := host.bind(entry.Engine{}).Worlds[0]()
	return timeline.NewSession(world.Rule()), nil
}

func ruleFuturesChangeInput(id string) []byte {
	return fmt.Appendf(nil, `{"law":%q}`, id)
}

var errRuleFuturesDone = errors.New("task-v1 has finished")

func ruleFuturesTickOptions(ctx context.Context, host taskHost) timeline.Options {
	return timeline.Options{
		Before: func(_ int, previous []byte) ([]byte, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			done, err := host.finished(previous)
			if err != nil {
				return nil, err
			}
			if done {
				return nil, errRuleFuturesDone
			}
			return nil, nil // Native default input: {} (task-v1 tick).
		},
	}
}

// The timeline writer joins errors from release with the callback error. Do
// not mistake a short, completed run plus a failed release for clean success.
func onlyRuleFuturesDone(err error) bool {
	for err != errRuleFuturesDone {
		joined, ok := err.(interface{ Unwrap() []error })
		if !ok || len(joined.Unwrap()) != 1 {
			return false
		}
		err = joined.Unwrap()[0]
	}
	return true
}

func checkRuleFuturesEvents(book timeline.History, change []byte) (timeline.Event, error) {
	var fork timeline.Event
	for _, event := range book.Events {
		switch event.Kind {
		case "step":
			if !bytes.Equal(event.Payload, taskObjectEmpty) {
				return timeline.Event{}, entry.Invalid(fmt.Sprintf("Rule futures requires the same default tick input on both sides (step %d)", event.Step))
			}
		case "fork":
			if change == nil || fork.Kind != "" || !bytes.Equal(event.Payload, change) {
				return timeline.Event{}, entry.Invalid("Rule futures accepts exactly one native change to the selected revised law")
			}
			fork = event
		}
	}
	return fork, nil
}

func ruleFuturesViews(ctx context.Context, host taskHost, book timeline.History, at int, law string) (map[int]map[string]any, error) {
	views := make(map[int]map[string]any, len(book.States)-at)
	for step, raw := range book.States[at:] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		state, _, err := host.saved(raw)
		if err != nil {
			return nil, err
		}
		if state.Law != law {
			return nil, entry.Invalid(fmt.Sprintf("The verified state at step %d has the wrong law", at+step))
		}
		// Only the authored observation is comparable. The host's law ID and
		// the private state must not create an apparent difference at the cut.
		var view map[string]any
		decoder := json.NewDecoder(bytes.NewReader(state.View))
		decoder.UseNumber()
		if err := decoder.Decode(&view); err != nil {
			return nil, fmt.Errorf("Read the authored view at step %d: %w", at+step, err)
		}
		views[at+step] = view
	}
	return views, nil
}
