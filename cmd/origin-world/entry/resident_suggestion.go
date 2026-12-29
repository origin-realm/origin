package entry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

var (
	noResidentSuggestionReview = errors.New("The question and review record do not match the current submission, passed by a different person from a different family, at the verified work prefix; use the review record ref from the recomputation log.")
	noResidentSuggestionOffer  = errors.New("The original question does not match the public question seal at this world head, or the submission is not one of its actions; the old material cannot be reattached.")
)

// ReadResidentSuggestion reopens an explicitly selected local work volume.
// ticket is the verification record ref, not its submission ticket or the
// archived report hash. The host supplies the verified current offer.
// Success confirms independent review of the exact original and body, not
// that the world adopted the suggestion.
func ReadResidentSuggestion(ctx context.Context, workRoot, question, ticket string, expected ResidentSuggestionQuestion) (LocalSuggestion, ResidentSuggestionSource, error) {
	adoption, source, err := ReadResidentTaskAdoption(ctx, workRoot, question, ticket, expected, false)
	return adoption.Suggestion, source, err
}

// ReadResidentTaskAdoption checks the exact original and reviewed body in a
// selected work volume. It is the only constructor of a reviewed v2 adoption.
func ReadResidentTaskAdoption(ctx context.Context, workRoot, question, ticket string, expected ResidentSuggestionQuestion, data bool) (LocalTaskAdoption, ResidentSuggestionSource, error) {
	if question == "" || strings.TrimSpace(question) != question || !residenceRef(ticket) {
		return LocalTaskAdoption{}, ResidentSuggestionSource{}, errors.New("Specify the absolute path to the local work volume, the original question ID, and the full review record ref.")
	}
	offer, err := NewResidentOfferForData(expected, data)
	if err != nil {
		return LocalTaskAdoption{}, ResidentSuggestionSource{}, err
	}
	dir, snapshot, err := openResidentSuggestionVolume(ctx, workRoot)
	if err != nil {
		if data && ctx.Err() == nil {
			err = noResidentSuggestionReview
		}
		return LocalTaskAdoption{}, ResidentSuggestionSource{}, err
	}
	step, err := readResidentSuggestionAt(ctx, dir, snapshot, len(snapshot.Log), question, oh.Ref(ticket), offer)
	if err != nil {
		return LocalTaskAdoption{}, ResidentSuggestionSource{}, err
	}
	suggestion := LocalSuggestion{World: expected.World, History: expected.History, At: expected.At,
		Digest: expected.Digest, Law: expected.Law, Action: step.action}
	ref := step.source.Reference()
	adoption := LocalTaskAdoption{Suggestion: suggestion, Source: &ref}
	if data {
		adoption.data = &reviewedResidentData{input: step.input, source: ref}
	}
	return adoption, step.source, nil
}

func openResidentSuggestionVolume(ctx context.Context, workRoot string) (string, oh.Snapshot, error) {
	if !filepath.IsAbs(workRoot) {
		return "", oh.Snapshot{}, bad("Specify the absolute path to the local work volume.")
	}
	if err := ctx.Err(); err != nil {
		return "", oh.Snapshot{}, err
	}
	volume := localResidence{residenceMount: residenceMount{dir: filepath.Clean(workRoot)}}
	snapshot, _, empty, err := volume.openLocal(ctx)
	if err != nil {
		return "", oh.Snapshot{}, err
	}
	if empty {
		return "", oh.Snapshot{}, noResidentSuggestionReview
	}
	return volume.dir, snapshot, nil
}

func residentSuggestionReviewAt(snapshot oh.Snapshot, step int, question string) (oh.Row, oh.Record, bool) {
	row, found := snapshot.RowAt(step, question)
	if !found || row.Task != question || row.Status != oh.Passed || row.Submission == nil ||
		row.Question.Material == "" || row.Question.MaterialChecker != "" || !resident.OnlyMaterial(row.Question) {
		return oh.Row{}, oh.Record{}, false
	}
	for i := step - 1; i >= 0; i-- {
		record := snapshot.Log[i]
		review := record.Entry.Verification
		if record.Rejection != "" || record.Entry.Task != question || review == nil {
			continue
		}
		if !review.Approved || review.After == nil || review.After.Predicate.ExitCode != 0 || review.Submission != row.Ticket {
			return oh.Row{}, oh.Record{}, false
		}
		// Ledger.Open already checked independence at each original step.
		// Its live preflights read today's state, so never apply them to a
		// review of a different row version at an earlier prefix.
		if step == len(snapshot.Log) &&
			(review.Submission != snapshot.ReviewTicket(question) || !snapshot.ReviewIndependent(record.Entry)) {
			return oh.Row{}, oh.Record{}, false
		}
		return row, record, true
	}
	return oh.Row{}, oh.Record{}, false
}

func readReviewedResidentDetailAt(ctx context.Context, dir string, snapshot oh.Snapshot, step int, question string, ticket oh.Ref) (resident.Detail, oh.Record, error) {
	row, receipt, ok := residentSuggestionReviewAt(snapshot, step, question)
	if !ok || receipt.Ref != ticket {
		return resident.Detail{}, oh.Record{}, noResidentSuggestionReview
	}
	archive, err := resident.Open(dir)
	if err != nil {
		return resident.Detail{}, oh.Record{}, invalidResidence()
	}
	detail, err := archive.DetailAt(ctx, snapshot, row, step)
	review := receipt.Entry.Verification
	if err != nil || detail.Submission == nil || detail.Receipt == nil ||
		detail.ReceiptRef != review.After.Predicate.Output || detail.Receipt.Contract != "" {
		return resident.Detail{}, oh.Record{}, noResidentSuggestionReview
	}
	return detail, receipt, nil
}

type reviewedResidentStep struct {
	action string
	input  []byte
	source ResidentSuggestionSource
	by     oh.Actor
}

func readResidentSuggestionAt(ctx context.Context, dir string, snapshot oh.Snapshot, step int, question string, ticket oh.Ref, offer ResidentOffer) (reviewedResidentStep, error) {
	detail, receipt, err := readReviewedResidentDetailAt(ctx, dir, snapshot, step, question, ticket)
	if err != nil {
		return reviewedResidentStep{}, err
	}
	action, input, err := readResidentOffer(detail.Original, detail.Body, offer)
	if err != nil {
		return reviewedResidentStep{}, err
	}
	if err := ctx.Err(); err != nil {
		return reviewedResidentStep{}, err
	}
	return reviewedResidentStep{action: action, input: input, by: detail.Task.Submission.By,
		source: reviewedResidentSource(snapshot, step, detail, receipt, offer.OfferRef)}, nil
}

func reviewedResidentSource(snapshot oh.Snapshot, step int, detail resident.Detail, receipt oh.Record, offerRef oh.Ref) ResidentSuggestionSource {
	return ResidentSuggestionSource{Question: detail.Task.Task, QuestionRef: detail.QuestionRef, OriginalRef: detail.OriginalRef,
		Submission: receipt.Entry.Verification.Submission, BodyRef: detail.Submission.Body, ReviewRef: receipt.Ref,
		WorkDigest: snapshot.PrefixDigest(step), offerRef: offerRef}
}

func matchedResidentOffer(original string, expected ResidentOffer) (ResidentOffer, bool) {
	fields := residenceObject([]byte(original))
	offer := ResidentOffer{View: fields["view"]}
	if expected.Version == residentOfferDataVersion {
		if len(fields) != 4 || json.Unmarshal(fields["version"], &offer.Version) != nil || offer.Version != expected.Version {
			return ResidentOffer{}, false
		}
	} else if len(fields) != 3 {
		return ResidentOffer{}, false
	}
	if object(offer.View) != nil ||
		json.Unmarshal(fields["actions"], &offer.Actions) != nil || json.Unmarshal(fields["offerRef"], &offer.OfferRef) != nil {
		return ResidentOffer{}, false
	}
	actual, err := json.Marshal(offer)
	want, expectedErr := json.Marshal(expected)
	return offer, err == nil && expectedErr == nil && bytes.Equal(actual, want)
}

func readResidentOffer(original, body string, expected ResidentOffer) (string, []byte, error) {
	offer, matches := matchedResidentOffer(original, expected)
	if !matches || len(body) > LocalReplyLimit || !utf8.ValidString(body) {
		return "", nil, noResidentSuggestionOffer
	}
	reply := residenceObject([]byte(body))
	var action string
	if json.Unmarshal(reply["action"], &action) != nil || action == "" || !slices.Contains(offer.Actions, action) {
		return "", nil, noResidentSuggestionOffer
	}
	if offer.Version == residentOfferDataVersion {
		if len(reply) != 2 || strings.ContainsAny(body, "\r\n") {
			return "", nil, noResidentSuggestionOffer
		}
		if withoutData, present := reply["withoutData"]; present {
			if !bytes.Equal(withoutData, []byte("true")) {
				return "", nil, noResidentSuggestionOffer
			}
			input, err := json.Marshal(taskAction{Action: action})
			if len(input) > LocalReplyLimit {
				return "", nil, bad("resident task input exceeds the native adoption limit")
			}
			return action, input, err
		}
		input, err := residentTaskDataInput(action, reply["data"])
		return action, input, err
	}
	if len(reply) != 1 {
		return "", nil, noResidentSuggestionOffer
	}
	input, err := json.Marshal(taskAction{Action: action})
	return action, input, err
}
