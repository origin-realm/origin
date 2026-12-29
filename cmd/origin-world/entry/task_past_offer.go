package entry

import (
	"context"
	"path/filepath"
)

var unavailablePastTaskOffer = bad("Could not reconstruct the old question from this cut in the selected history")

// PastResidentTaskOffer reconstructs a public original, not a live question
// or evidence that the question was offered at the time. It opens no writer
// or work volume and does not enter the live decision exchange.
func (e Engine) PastResidentTaskOffer(ctx context.Context, world, history string, at int) (ResidentOffer, error) {
	if e.Root == "" || e.LocalTaskRuleID == "" || world != e.LocalTaskRuleID || !valid(history) || at < 0 {
		return ResidentOffer{}, unavailablePastTaskOffer
	}
	if err := ctx.Err(); err != nil {
		return ResidentOffer{}, err
	}
	w, err := e.find(world)
	if err != nil || at >= w.Steps {
		return ResidentOffer{}, unavailablePastTaskOffer
	}
	root, err := filepath.Abs(e.Root)
	if err != nil || cleanPath(root, world, history) != nil {
		return ResidentOffer{}, unavailablePastTaskOffer
	}
	dir := filepath.Join(root, world, history)
	original, err := localBookIdentity(dir)
	if err != nil {
		return ResidentOffer{}, unavailablePastTaskOffer
	}

	// VerifyPrefix uses the read locks and verifies the whole committed
	// history. Its prefix includes the law changes at this exact boundary.
	book, prefix, err := e.session(w).VerifyPrefix(dir, at)
	if err != nil || at >= len(book.States)-1 || at < book.ForkAt {
		return ResidentOffer{}, unavailablePastTaskOffer
	}
	if err := ctx.Err(); err != nil {
		return ResidentOffer{}, err
	}
	_, question, err := taskLocalQuestion(w, book.States[at], history, at, prefix)
	if err != nil {
		return ResidentOffer{}, unavailablePastTaskOffer
	}
	var offer ResidentOffer
	// Enforce the live resident-offer size limit as well as its exact seal.
	if err := sendTaskOffer(question, func(q ResidentSuggestionQuestion, _ []byte) error {
		var err error
		offer, err = NewResidentOffer(q)
		return err
	}); err != nil {
		return ResidentOffer{}, unavailablePastTaskOffer
	}
	if localSameBook(dir, original) != nil {
		return ResidentOffer{}, unavailablePastTaskOffer
	}
	if err := ctx.Err(); err != nil {
		return ResidentOffer{}, err
	}
	return offer, nil
}
