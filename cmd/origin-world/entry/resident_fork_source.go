package entry

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/pack"
)

const (
	residentForkFirstLine   = "I propose starting a fork from the rule in the sole evidence attachment."
	residentForkSourceLimit = 16 << 10
)

var (
	noResidentForkOffer = errors.New("The question does not match the public three-key question seal recomputed from that old cut.")
	noResidentForkBody  = errors.New("The submission must start with the exact fork proposal, continue with a non-empty response, and include exactly one unchanged UTF-8 evidence attachment, at most 16 KiB.")
	noResidentForkRule  = errors.New("The source in the sole evidence attachment does not match the local source explicitly selected by the operator.")
)

// ResidentForkReference is the work evidence for a law-changing fork, never
// a credential. It includes no selected pathname, attachment label or text.
type ResidentForkReference struct {
	ResidentSuggestionReference
	RuleSHA256 oh.Ref `json:"ruleSha256"`
}

// Validate checks structure only; it does not claim a work-volume match.
func (ref ResidentForkReference) Validate() error {
	if err := ref.ResidentSuggestionReference.Validate(); err != nil {
		return err
	}
	if displayRef(ref.RuleSHA256) == "" {
		return bad("The fork source must include the complete source-text fingerprint.")
	}
	return nil
}

// residentForkOffer recomputes the original from one verified parent cut.
// prefixRoot must be the native root at that cut, not the later journal head.
func residentForkOffer(w pack.World, state []byte, history string, at int, prefixRoot string) (ResidentOffer, error) {
	_, question, err := taskLocalQuestion(w, state, history, at, prefixRoot)
	if err != nil {
		return ResidentOffer{}, err
	}
	return NewResidentOffer(question)
}

// readResidentForkSource compares the same operator-selected in-memory
// source that the host compiled. It never opens a law file or returns its bytes.
func readResidentForkSource(ctx context.Context, workRoot, question string, ticket oh.Ref, offer ResidentOffer, selectedRule []byte) (ResidentForkReference, error) {
	if question == "" || strings.TrimSpace(question) != question || displayRef(ticket) == "" {
		return ResidentForkReference{}, bad("Specify the absolute path to the local work volume, the original question ID, and the full review record ref.")
	}
	if len(selectedRule) == 0 || len(selectedRule) > residentForkSourceLimit || !utf8.Valid(selectedRule) {
		return ResidentForkReference{}, noResidentForkRule
	}
	dir, snapshot, err := openResidentForkVolume(ctx, workRoot)
	if err != nil {
		return ResidentForkReference{}, err
	}
	review, err := readResidentForkAt(ctx, dir, snapshot, len(snapshot.Log), question, ticket, offer, selectedRule)
	return review.ref, err
}

func openResidentForkVolume(ctx context.Context, workRoot string) (string, oh.Snapshot, error) {
	dir, snapshot, err := openResidentSuggestionVolume(ctx, workRoot)
	if err != nil {
		return "", oh.Snapshot{}, err
	}
	if _, continued := snapshot.Continuation(); continued || snapshot.HistoricalRefusal() != "" {
		return "", oh.Snapshot{}, noResidentSuggestionReview
	}
	return dir, snapshot, nil
}

type residentForkReview struct {
	ref                        ResidentForkReference
	submittedBy, reviewedBy    oh.Actor
	submissionStep, reviewStep int
	workCutoff                 int
	current                    bool
}

func readResidentForkAt(ctx context.Context, dir string, snapshot oh.Snapshot, step int, question string, ticket oh.Ref, offer ResidentOffer, selectedRule []byte) (residentForkReview, error) {
	detail, receipt, err := readReviewedResidentDetailAt(ctx, dir, snapshot, step, question, ticket)
	if err != nil {
		return residentForkReview{}, err
	}
	if detail.Task.Question.Kind != oh.Research || detail.Contract != "" {
		return residentForkReview{}, noResidentSuggestionReview
	}
	if _, matches := matchedResidentOffer(detail.Original, offer); !matches {
		return residentForkReview{}, noResidentForkOffer
	}
	if err := checkResidentForkBody([]byte(detail.Body), selectedRule); err != nil {
		return residentForkReview{}, err
	}
	if err := ctx.Err(); err != nil {
		return residentForkReview{}, err
	}
	source := reviewedResidentSource(snapshot, step, detail, receipt, offer.OfferRef)
	ref := ResidentForkReference{ResidentSuggestionReference: source.Reference(), RuleSHA256: oh.BytesDigest(selectedRule)}
	if err := ref.Validate(); err != nil {
		return residentForkReview{}, err
	}
	return residentForkReview{ref: ref, submittedBy: detail.Task.Submission.By,
		reviewedBy: receipt.Entry.Verification.By, reviewStep: receipt.Step}, nil
}

func checkResidentForkBody(body []byte, selectedRule []byte) error {
	answer, appendix, err := resident.SplitBodyEvidence(body)
	if err != nil || len(appendix.Files) != 1 {
		return noResidentForkBody
	}
	line, prose, found := bytes.Cut(answer, []byte{'\n'})
	if !found || string(bytes.TrimSuffix(line, []byte{'\r'})) != residentForkFirstLine || len(bytes.TrimSpace(prose)) == 0 {
		return noResidentForkBody
	}
	file := appendix.Files[0]
	if len(file.Data) == 0 || len(file.Data) > residentForkSourceLimit || !utf8.Valid(file.Data) {
		return noResidentForkBody
	}
	// SplitBodyEvidence verifies the appendix digest. Independently compare
	// that digest and the actual bytes against the selected snapshot.
	if file.SHA256 != oh.BytesDigest(selectedRule) || !bytes.Equal(file.Data, selectedRule) {
		return noResidentForkRule
	}
	return nil
}

// verifyResidentForkSource rechecks the exact observed work prefix, not a
// replacement current answer. Its success says nothing about authorization.
func verifyResidentForkSource(ctx context.Context, workRoot string, evidence ResidentForkReference, offer ResidentOffer, selectedRule []byte) (residentForkReview, error) {
	return verifyResidentForkSourceFrom(ctx, evidence, offer, selectedRule, func() (string, oh.Snapshot, error) {
		return openResidentForkVolume(ctx, workRoot)
	})
}

func verifyResidentForkSourceFrom(ctx context.Context, evidence ResidentForkReference, offer ResidentOffer, selectedRule []byte, volume func() (string, oh.Snapshot, error)) (residentForkReview, error) {
	if err := evidence.Validate(); err != nil {
		return residentForkReview{}, err
	}
	if evidence.OfferRef != offer.OfferRef {
		return residentForkReview{}, noResidentForkOffer
	}
	if evidence.RuleSHA256 != oh.BytesDigest(selectedRule) {
		return residentForkReview{}, noResidentForkRule
	}
	dir, snapshot, err := volume()
	if err != nil {
		return residentForkReview{}, err
	}
	question, cut, err := locateResidentWorkCut(snapshot, evidence.ResidentSuggestionReference, "The selected work volume has no verifiable prefix recorded when the fork was created.")
	if err != nil {
		return residentForkReview{}, err
	}
	actual, err := readResidentForkAt(ctx, dir, snapshot, cut, question, evidence.ReviewRef, offer, selectedRule)
	if err != nil {
		return residentForkReview{}, err
	}
	if actual.ref != evidence {
		return residentForkReview{}, bad("The fork source fingerprint does not match the original question ticket.")
	}
	actual.workCutoff = cut
	actual.current = residentReviewIsCurrent(snapshot, question, evidence.ReviewRef)
	// This is a coordinate, not an additional acceptance check. Resolve
	// the exact submission ticket from the already opened snapshot.
	for _, submitted := range slices.Backward(snapshot.Log[:cut]) {
		if submitted.Step >= actual.reviewStep || submitted.Rejection != "" || submitted.Entry.Task != question || submitted.Entry.Submission == nil {
			continue
		}
		if row, ok := snapshot.RowAt(submitted.Step, question); ok && row.Ticket == evidence.Submission {
			actual.submissionStep = submitted.Step
			break
		}
	}
	return actual, nil
}
