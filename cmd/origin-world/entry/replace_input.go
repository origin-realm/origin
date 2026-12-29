package entry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// inputReplay is the bounded native write shared by the two fork modes.
// An intent constraint is present only when each input is a fresh action.
type inputReplay struct {
	at, to         int
	base           []byte
	inputs         [][]byte
	intents        []string
	step, position int // last committed callback; position is zero before the fork commits
	fork           timeline.Event
}

type inputReplacement struct {
	inputReplay
	parent, sourceDigest string
	oldIntent, newIntent string
	sourceMatch          string
}

func prepareInputReplacement(ctx context.Context, session *timeline.Session, dir string, w pack.World, r Request) (nativeRunInput, error) {
	return (commandCall{}).prepareInputReplacement(ctx, session, dir, w, r)
}

func (call commandCall) prepareInputReplacement(ctx context.Context, session *timeline.Session, dir string, w pack.World, r Request) (nativeRunInput, error) {
	if err := ctx.Err(); err != nil {
		return nativeRunInput{}, err
	}
	if err := checkReplacementObject(r.ReplaceInput); err != nil {
		return nativeRunInput{}, err
	}
	native, err := prepareReplacementSource(ctx, session, dir, w, r, call.recentSourceMatch != "")
	if err != nil {
		return nativeRunInput{}, err
	}
	replacement := bytes.Clone(r.ReplaceInput)
	plan := native.replacement
	if call.recentSourceMatch != "" && plan.sourceMatch != call.recentSourceMatch {
		return nativeRunInput{}, recentReplacementChanged
	}
	intent, err := plan.resolveReplacement(w, replacement)
	if err != nil {
		return nativeRunInput{}, err
	}
	plan.inputs[0], plan.newIntent = replacement, intent
	return native, nil
}

func checkReplacementObject(raw []byte) error {
	if err := object(raw); err != nil {
		return err
	}
	if localAnswerInput(raw) {
		return bad("replace_input cannot record a direct resident response; use local decide")
	}
	if !utf8.Valid(raw) || !ordinaryInput(raw) {
		return bad("replace_input accepts only one ordinary action object; model records are not allowed")
	}
	return nil
}

// Both the read-only options and the native fork use this same eligibility
// check on the explicitly selected historical interval.
func prepareReplacementSource(ctx context.Context, session *timeline.Session, dir string, w pack.World, r Request, recent bool) (nativeRunInput, error) {
	at, to := *r.At, *r.To
	if recent && writer(dir) != nil {
		return nativeRunInput{}, recentReplacementChanged
	}
	parent, physicalID, err := captureLocalBook(dir, recent)
	if err != nil {
		return nativeRunInput{}, err
	}
	book, prefix, err := session.VerifyPrefix(dir, at)
	if err != nil {
		return nativeRunInput{}, err
	}
	if recent && (r.SourceDigest == nil || to != at+1 || to != len(book.States)-1 || book.Digest != *r.SourceDigest) {
		return nativeRunInput{}, recentReplacementChanged
	}
	steps, ok := nativeStepRange(book, at, to)
	if !ok {
		return nativeRunInput{}, bad("The parent ledger must contain complete step-by-step inputs in (at, to], with no forks or missing steps")
	}
	// Bind M to this same capture, not to the live head. The native write
	// checks N again but must use the captured inputs even if the head moves.
	sourceRoot := steps[len(steps)-1].Digest
	if r.SourceDigest != nil && sourceRoot != *r.SourceDigest {
		return nativeRunInput{}, bad("The parent ledger's original root at the explicitly selected endpoint has changed; inspect the original history again")
	}
	if err := localSameBook(dir, parent); err != nil {
		return nativeRunInput{}, err
	}
	base := book.States[at]
	forkState, err := w.Change(at, bytes.Clone(base), bytes.Clone(r.Change))
	if err != nil {
		return nativeRunInput{}, fmt.Errorf("The world rejects a fork with no changes: %w", err)
	}
	if !bytes.Equal(base, forkState) {
		return nativeRunInput{}, bad("An empty change at this cut point would change the state, so replacing only the next-step input is not allowed")
	}
	plan := &inputReplacement{
		parent: r.History, sourceDigest: sourceRoot,
		inputReplay: inputReplay{at: at, to: to, base: base, inputs: make([][]byte, len(steps))},
	}
	for i, step := range steps {
		if err := ctx.Err(); err != nil {
			return nativeRunInput{}, err
		}
		if localAnswerInput(step.Payload) {
			return nativeRunInput{}, bad(fmt.Sprintf("Step %d of the parent ledger is a direct resident response; this segment cannot be replayed", step.Step))
		}
		if !ordinaryInput(step.Payload) {
			return nativeRunInput{}, bad(fmt.Sprintf("step %d of the parent ledger has no ordinary action input or includes a model record", step.Step))
		}
		intent, err := w.StepIntent(step.Step, book.States[step.Step-1], step.Payload)
		if err != nil {
			return nativeRunInput{}, fmt.Errorf("Cannot verify the action at step %d of the parent ledger: %w", step.Step, err)
		}
		if intent.Identity == "" {
			return nativeRunInput{}, bad(fmt.Sprintf("No action was executed at step %d of the parent ledger; this segment cannot be replayed", step.Step))
		}
		// A replacement must not fork successfully and then run into a
		// one-shot input which was never eligible to be reapplied.
		if intent.SingleUse {
			return nativeRunInput{}, bad(fmt.Sprintf("Step %d of the parent ledger contains one-time input; this segment cannot be replayed", step.Step))
		}
		if i == 0 {
			plan.oldIntent = intent.Identity
		}
		plan.inputs[i] = step.Payload
	}
	native := nativeRunInput{expectedForkPrefix: prefix, forkChange: r.Change, forkParent: parent, replacement: plan}
	if recent {
		plan.sourceMatch = string(spec.DigestOf([]byte(r.History + "\n" + physicalID + "\n" + sourceRoot)))
		native.expectedForkHead = sourceRoot
	}
	return native, nil
}

func (p *inputReplacement) resolveReplacement(w pack.World, input []byte) (string, error) {
	intent, err := w.StepIntent(p.at+1, p.base, input)
	if err != nil {
		return "", bad(err.Error())
	}
	if !isDifferentExplicitIntent(p.oldIntent, intent) {
		return "", bad("replace_input must explicitly select a real action different from the next action in the parent ledger")
	}
	return intent.Identity, nil
}

func isDifferentExplicitIntent(old string, alternative pack.StepIntent) bool {
	return old != "" && alternative.Explicit && alternative.Identity != "" && alternative.Identity != old
}

// The native host treats top-level model and local answer fields as
// records, not ordinary inputs. This mode neither accepts nor duplicates them.
func ordinaryInput(raw []byte) bool {
	var fields map[string]json.RawMessage
	return json.Unmarshal(raw, &fields) == nil && fields != nil && fields["model"] == nil && fields[pack.LocalAnswerKey] == nil
}

func localAnswerInput(raw []byte) bool {
	var fields map[string]json.RawMessage
	return json.Unmarshal(raw, &fields) == nil && fields[pack.LocalAnswerKey] != nil
}

func (p *inputReplay) input(w pack.World, step int, previous []byte) ([]byte, error) {
	index := step - p.at - 1
	if index < 0 || index >= len(p.inputs) {
		return nil, errors.New("Replay step is outside the verified parent-ledger range")
	}
	raw := p.inputs[index]
	intent, err := w.StepIntent(step, previous, raw)
	if err != nil {
		return nil, fmt.Errorf("Cannot replay input at step %d of the child ledger: %w", step, err)
	}
	if intent.Identity == "" {
		return nil, finished
	}
	if p.intents != nil {
		if !intent.Explicit || intent.SingleUse || intent.Identity != p.intents[index] {
			return nil, bad(fmt.Sprintf("Step %d of the child ledger cannot explicitly select the borrowed action", step))
		}
		if err := w.AllowsInput(step, previous, raw); err != nil {
			return nil, err
		}
	}
	return raw, nil
}

func (p *inputReplay) matchesReadback(book timeline.History) bool {
	cut := nativeEventBoundary(book, p.at)
	if cut == 0 {
		return false
	}
	fork := book.Events[cut-1]
	if fork.Kind != "fork" || fork.Step != p.at || fork.Position != p.fork.Position ||
		fork.Parent != p.fork.Parent || fork.Digest != p.fork.Digest || !bytes.Equal(fork.Payload, p.fork.Payload) {
		return false
	}
	if p.step == p.at {
		return fork.Position == p.position // Only the fork was confirmed.
	}
	steps, ok := nativeStepRange(book, p.at, p.step)
	if !ok || len(steps) > len(p.inputs) || steps[len(steps)-1].Position != p.position {
		return false
	}
	// A sibling can have the same fork and positions. Compare the exact
	// native input strings, not just the resulting direction or state.
	for i, step := range steps {
		if !bytes.Equal(step.Payload, p.inputs[i]) {
			return false
		}
	}
	return true
}

func (p *inputReplacement) finish(session *timeline.Session, dir string, book timeline.History, runErr error, emit Emit) error {
	return p.inputReplay.finish(session, dir, book, runErr, emit, "replace_input", Row{
		"parent":        Row{"history": p.parent, "step": p.to, "digest": p.sourceDigest},
		"replaced_step": p.at + 1, "old_intent": p.oldIntent, "new_intent": p.newIntent, "applied": p.step > p.at,
	})
}

func (p *inputReplay) finish(session *timeline.Session, dir string, book timeline.History, runErr error, emit Emit, key string, receipt Row) error {
	if p.position == 0 {
		return runErr // No child boundary was confirmed.
	}
	child := Row{"step": p.step, "position": p.position}
	if len(book.Events) > 0 && book.Events[len(book.Events)-1].Position == p.position {
		child["digest"] = book.Digest
	} else if captured, root, err := session.VerifyPrefix(dir, p.step); err == nil && p.matchesReadback(captured) {
		// A native write error can discard the returned History even though
		// a preceding callback confirmed a committed boundary. A fresh root
		// is evidence only when the captured prefix matches the inputs used.
		child["digest"] = root
	}
	receipt["child"] = child
	receipt["complete"] = p.step == p.to
	if p.step < p.to {
		receipt["unknown_from"] = p.step + 1
	}
	reason := "reached"
	switch {
	case errors.Is(runErr, stopped):
		reason, runErr = "stopped", nil
	case errors.Is(runErr, finished):
		reason, runErr = "done", nil
	case runErr != nil:
		reason = "failed"
	}
	return errors.Join(runErr, emit(Row{"type": "end", "step": p.step, "reason": reason, key: receipt}))
}
