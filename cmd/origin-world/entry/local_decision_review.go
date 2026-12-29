package entry

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
)

// LocalDecisionReview is a present-day projection, not a decision question or
// proof that a question was delivered. It carries no reply authority.
type LocalDecisionReview struct {
	Kind              string          `json:"kind"`
	Notice            string          `json:"notice"`
	World             string          `json:"world"`
	History           string          `json:"history"`
	Step              int             `json:"step"`
	BeforePrefix      string          `json:"before_prefix"`
	ReconstructedView json.RawMessage `json:"reconstructed_view"`
}

// ReviewLocalDecision is for a local operator who can read the whole book.
// Read the native answer and its preceding cut from one verified snapshot.
// Never enter a reply, handoff, provider, or write path.
func (e Engine) ReviewLocalDecision(ctx context.Context, world, history string, step int) (LocalDecisionReview, error) {
	if e.Root == "" || !valid(history) || step < 1 {
		return LocalDecisionReview{}, bad("Reviewing a direct response requires a local ledger, valid history, and a positive step number")
	}
	program, err := e.selectProgram(world)
	if err != nil {
		return LocalDecisionReview{}, err
	}
	seat := program.seat
	if !seat.NativeRecord || seat.Question == nil || seat.Prior == nil {
		return LocalDecisionReview{}, bad("This world has no native resident responses available for review")
	}
	if step > program.world.Steps {
		return LocalDecisionReview{}, bad("The review step number is outside this world's step range")
	}
	root, err := filepath.Abs(e.Root)
	if err != nil {
		return LocalDecisionReview{}, err
	}
	if err := ctx.Err(); err != nil {
		return LocalDecisionReview{}, err
	}
	if err := cleanPath(root, world, history); err != nil {
		return LocalDecisionReview{}, localUnconfirmedDecision(step)
	}
	dir := filepath.Join(root, world, history)
	original, err := localBookIdentity(dir)
	if err != nil {
		return LocalDecisionReview{}, localUnconfirmedDecision(step)
	}
	at := step - 1
	// VerifyPrefix replays the whole committed book; only the returned root
	// stops at the preceding cut. The recorded answer below is already verified.
	h, prefix, err := program.newReader().VerifyPrefix(dir, at)
	if err != nil {
		return LocalDecisionReview{}, localUnconfirmedDecision(step)
	}
	if recordedLocalChoice(seat, h, step) == "" {
		return LocalDecisionReview{}, fmt.Errorf("No verifiable native resident response at step %d", step)
	}
	if err := ctx.Err(); err != nil {
		return LocalDecisionReview{}, err
	}
	choice, err := seat.Question(step, h.States[at])
	if err != nil {
		return LocalDecisionReview{}, err
	}
	view, err := json.Marshal(choice.Question)
	if err != nil {
		return LocalDecisionReview{}, err
	}
	if len(view) > localQuestionLimit {
		return LocalDecisionReview{}, bad("The local decision view exceeds the size limit")
	}
	if err := ctx.Err(); err != nil {
		return LocalDecisionReview{}, err
	}
	if err := localSameBook(dir, original); err != nil {
		return LocalDecisionReview{}, localUnconfirmedDecision(step)
	}
	return LocalDecisionReview{
		Kind:              "local-decision-review/v1",
		Notice:            "For review only; this is not a new question. Re-project the information visible before the direct response using the currently selected local rules; this does not prove what was actually delivered at the time.",
		World:             world,
		History:           history,
		Step:              step,
		BeforePrefix:      prefix,
		ReconstructedView: view,
	}, nil
}
