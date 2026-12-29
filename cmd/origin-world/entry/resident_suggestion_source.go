package entry

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/origin-realm/origin/worldpack/oh"
)

// VerifyResidentSuggestionSource checks what a native action records about
// the work ledger. The host must supply the verified world offer before that
// action, not a new question or the current world state. On success the bool
// says only whether the work review is still current in this volume.
func VerifyResidentSuggestionSource(ctx context.Context, workRoot string, evidence ResidentSuggestionReference, expected ResidentSuggestionQuestion, action string) (currentReview bool, err error) {
	input, err := json.Marshal(taskAction{Action: action})
	if err != nil {
		return false, err
	}
	match, err := verifyResidentRecordedSource(ctx, workRoot, RecordedResidentSource{residentActionVersion, evidence}, expected, input)
	return match.current, err
}

type residentReviewMatch struct {
	current bool
	by      *oh.Actor
}

func verifyResidentRecordedSource(ctx context.Context, workRoot string, evidence RecordedResidentSource, expected ResidentSuggestionQuestion, input []byte) (residentReviewMatch, error) {
	offer, err := recordedResidentOffer(evidence, expected)
	if err != nil {
		return residentReviewMatch{}, err
	}
	dir, snapshot, err := openResidentSuggestionVolume(ctx, workRoot)
	if err != nil {
		if evidence.Version == residentDataActionVersion && ctx.Err() == nil {
			err = noResidentSuggestionReview
		}
		return residentReviewMatch{}, err
	}
	return verifyResidentSuggestionSnapshot(ctx, dir, snapshot, evidence, offer, input)
}

func recordedResidentOffer(evidence RecordedResidentSource, expected ResidentSuggestionQuestion) (ResidentOffer, error) {
	if err := evidence.Validate(); err != nil {
		return ResidentOffer{}, err
	}
	offer, err := NewResidentOfferForData(expected, evidence.Version == residentDataActionVersion)
	if err != nil {
		return ResidentOffer{}, err
	}
	if offer.OfferRef != evidence.OfferRef {
		return ResidentOffer{}, noResidentSuggestionOffer
	}
	return offer, nil
}

func verifyResidentSuggestionSnapshot(ctx context.Context, dir string, snapshot oh.Snapshot, evidence RecordedResidentSource, offer ResidentOffer, input []byte) (residentReviewMatch, error) {
	question, cut, err := locateResidentWorkCut(snapshot, evidence.ResidentSuggestionReference, "The selected work volume has no verifiable prefix recorded when the suggestion was adopted.")
	if err != nil {
		return residentReviewMatch{}, err
	}
	step, err := readResidentSuggestionAt(ctx, dir, snapshot, cut, question, evidence.ReviewRef, offer)
	if err != nil {
		return residentReviewMatch{}, err
	}
	if !bytes.Equal(step.input, input) || step.source.Reference() != evidence.ResidentSuggestionReference {
		return residentReviewMatch{}, bad("The complete input or source fingerprint in the adoption record does not match the original question ticket.")
	}
	match := residentReviewMatch{current: residentReviewIsCurrent(snapshot, question, evidence.ReviewRef)}
	if evidence.Version == residentDataActionVersion {
		by := residenceActor(step.by)
		if by.Name != "" && by.Family != "" {
			match.by = &by
		}
	}
	return match, nil
}

func locateResidentWorkCut(snapshot oh.Snapshot, evidence ResidentSuggestionReference, missingPrefixMessage string) (string, int, error) {
	var question string
	for _, record := range snapshot.Log {
		if record.Ref == evidence.QuestionRef && record.Rejection == "" && record.Entry.Question != nil {
			question = record.Entry.Task
		}
		if snapshot.PrefixDigest(record.Step) == evidence.WorkDigest {
			return question, record.Step, nil
		}
	}
	return "", 0, bad(missingPrefixMessage)
}

func residentReviewIsCurrent(snapshot oh.Snapshot, question string, ticket oh.Ref) bool {
	_, current, ok := residentSuggestionReviewAt(snapshot, len(snapshot.Log), question)
	return ok && current.Ref == ticket
}
