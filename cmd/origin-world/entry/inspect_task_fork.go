package entry

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// LocalTaskForkInspection identifies the directly recorded fork of one child.
// A work-volume match is reported only when that volume is explicitly checked.
type LocalTaskForkInspection struct {
	Summary       *LocalTaskForkSummary `json:"summary,omitempty"`
	World         string                `json:"world"`
	History       string                `json:"history"`
	Parent        string                `json:"parent"`
	At            int                   `json:"at"`
	Position      int                   `json:"position"`
	ParentDigest  string                `json:"parentDigest"`
	Law           string                `json:"law,omitempty"`
	Recorded      bool                  `json:"recorded"`
	Source        *RecordedResidentFork `json:"source,omitempty"`
	Matched       bool                  `json:"matched,omitempty"`
	CurrentReview *bool                 `json:"currentReview,omitempty"`
}

// InspectLocalTaskFork uses verified native ancestry, not a child state's
// digest or a claimed source path. lookup only indexes sources already
// selected and compiled by the local CLI, never a pathname from the journal.
func (e Engine) InspectLocalTaskFork(ctx context.Context, world, history, workRoot string, lookup func(lawID string) ([]byte, bool)) (LocalTaskForkInspection, error) {
	var result LocalTaskForkInspection
	if e.Root == "" || !valid(history) || e.LocalTaskRuleID == "" || world != e.LocalTaskRuleID {
		return result, bad("inspect-fork needs an explicit task-v1 world and child history")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	w, err := e.find(world)
	if err != nil {
		return result, err
	}
	if err := cleanPath(e.Root, world, history); err != nil {
		return result, err
	}
	dir := filepath.Join(e.Root, world, history)
	original, err := localBookIdentity(dir)
	if err != nil {
		return LocalTaskForkInspection{}, err
	}
	session := e.session(w)
	book, err := session.Verify(dir)
	if err != nil {
		return LocalTaskForkInspection{}, err
	}
	var reviewSource forkReviewSource
	if workRoot != "" {
		reviewSource = func(evidence ResidentForkReference, offer ResidentOffer, selected []byte) (residentForkReview, error) {
			return verifyResidentForkSource(ctx, workRoot, evidence, offer, selected)
		}
	}
	result, err = e.inspectVerifiedLocalTaskFork(session, w, history, book, lookup, reviewSource)
	if err != nil {
		return LocalTaskForkInspection{}, err
	}
	if err := ctx.Err(); err != nil {
		return LocalTaskForkInspection{}, err
	}
	if err := localSameBook(dir, original); err != nil {
		return LocalTaskForkInspection{}, err
	}
	return result, nil
}

type forkReviewSource func(ResidentForkReference, ResidentOffer, []byte) (residentForkReview, error)

// inspectVerifiedLocalTaskFork keeps the direct fork check independent of how
// the caller obtained the child's book and the work volume.
func (e Engine) inspectVerifiedLocalTaskFork(session *timeline.Session, w pack.World, history string, book timeline.History, lookup func(string) ([]byte, bool), reviewSource forkReviewSource) (LocalTaskForkInspection, error) {
	var direct timeline.Event
	var directIndex int
	for index, event := range slices.Backward(book.Events) {
		if event.Kind == "fork" {
			direct, directIndex = event, index
			break
		}
	}
	if !valid(direct.Parent) || direct.Step != book.ForkAt || direct.Digest != book.ForkDigest {
		return LocalTaskForkInspection{}, bad("inspect-fork needs a directly committed child fork")
	}
	change, source, err := DecodeRecordedTaskFork(direct.Payload)
	if err != nil {
		return LocalTaskForkInspection{}, err
	}
	result := LocalTaskForkInspection{World: w.ID, History: history, Parent: direct.Parent,
		At: direct.Step, Position: direct.Position, ParentDigest: direct.Digest, Recorded: source != nil, Source: source}
	if source != nil {
		law, err := residentTaskForkLaw(change)
		if err != nil {
			return LocalTaskForkInspection{}, err
		}
		result.Law = law
		if err := cleanPath(e.Root, w.ID, direct.Parent); err != nil {
			return LocalTaskForkInspection{}, err
		}
		parentDir := filepath.Join(e.Root, w.ID, direct.Parent)
		parent, prefix, err := session.VerifyPrefix(parentDir, direct.Step)
		if err != nil {
			return LocalTaskForkInspection{}, err
		}
		if prefix != direct.Digest {
			return LocalTaskForkInspection{}, timeline.ErrRootChanged
		}
		offer, err := residentForkOffer(w, parent.States[direct.Step], direct.Parent, direct.Step, prefix)
		if err != nil {
			return LocalTaskForkInspection{}, err
		}
		if source.OfferRef != offer.OfferRef {
			return LocalTaskForkInspection{}, noResidentForkOffer
		}
		if reviewSource != nil {
			if lookup == nil {
				return LocalTaskForkInspection{}, noResidentForkRule
			}
			selected, ok := lookup(law)
			if !ok {
				return LocalTaskForkInspection{}, noResidentForkRule
			}
			review, err := reviewSource(source.ResidentForkReference, offer, selected)
			if err != nil {
				return LocalTaskForkInspection{}, err
			}
			result.Matched, result.CurrentReview = true, &review.current
			result.Summary = summarizeLocalTaskFork(w, book, directIndex, offer.Actions, review)
		}
	}
	return result, nil
}
