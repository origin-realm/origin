package entry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// LocalTaskCorrespondence is a projection of the selected work book today,
// matched to the question after one world step. The two clocks are unrelated.
type LocalTaskCorrespondence struct {
	Lines           []string                          `json:"lines"`
	HasNextQuestion bool                              `json:"hasNextQuestion"`
	Questions       []LocalTaskCorrespondenceQuestion `json:"questions"`
	WorkDigest      string                            `json:"workDigest"`
	ReviewNotes     map[oh.Ref]LocalTaskReviewNote    `json:"reviewNotes,omitempty"`
}

// LocalTaskCorrespondenceQuestion omits the work task's name, original and body.
type LocalTaskCorrespondenceQuestion struct {
	QuestionRef  oh.Ref                        `json:"questionRef"`
	QuestionStep int                           `json:"questionStep"`
	OriginalRef  oh.Ref                        `json:"originalRef"`
	OfferRef     oh.Ref                        `json:"offerRef"`
	DataOffer    bool                          `json:"dataOffer"`
	Status       oh.Status                     `json:"status"`
	Submissions  []resident.OriginalSubmission `json:"submissions"`
}

// LocalTaskReviewNote marks any stored prose excerpt as incomplete.
type LocalTaskReviewNote struct {
	Text    string `json:"text,omitempty"`
	Excerpt bool   `json:"excerpt,omitempty"`
	Hidden  bool   `json:"hidden,omitempty"`
}

func (e Engine) showTaskCorrespondence(ctx context.Context, dir string, w pack.World, r Request, workRoot string, lookup func(string) ([]byte, bool), emit Emit) error {
	original, err := localBookIdentity(dir)
	if err != nil {
		return err
	}
	session := e.session(w)
	var book timeline.History
	var at int
	var prefix string
	if r.At == nil {
		book, err = session.Verify(dir)
		at, prefix = len(book.States)-1, book.Digest
	} else {
		at = *r.At
		book, prefix, err = session.VerifyPrefix(dir, at)
	}
	if err != nil {
		return err
	}
	if at < book.ForkAt {
		return bad("The selected child history had not forked yet at this step; explicitly select the history that was current then")
	}
	workDir, work, err := openResidentForkVolume(ctx, workRoot)
	if err != nil {
		return err
	}
	var fork LocalTaskForkInspection
	var witness *LocalTaskForkWitness
	if r.At == nil && book.ForkAt >= 0 {
		reviewSource := func(evidence ResidentForkReference, offer ResidentOffer, selected []byte) (residentForkReview, error) {
			review, err := verifyResidentForkSourceFrom(ctx, evidence, offer, selected, func() (string, oh.Snapshot, error) {
				return workDir, work, nil
			})
			if err == nil {
				witness = taskForkWitness(ctx, workDir, work, offer, selected, review)
			}
			return review, err
		}
		fork, err = e.inspectVerifiedLocalTaskFork(session, w, r.History, book, lookup, reviewSource)
		if err != nil {
			return err
		}
	}
	info, err := projectTaskCorrespondence(ctx, w, book.States[at], r.History, at, prefix, workDir, work)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := localSameBook(dir, original); err != nil {
		return err
	}
	return e.showVerified(worldProgram{world: w}, r, book, func(row Row) error {
		row["correspondence"] = info
		if fork.Matched {
			row["fork_inspection"] = &fork
			if witness != nil {
				witness.Parent, witness.At, witness.ForkPosition = fork.Parent, fork.At, fork.Position
				witness.Lines = witness.lines()
				row["fork_witness"] = witness
			}
		}
		return emit(row)
	})
}

func projectTaskCorrespondence(ctx context.Context, w pack.World, state []byte, history string, at int, prefix, workDir string, work oh.Snapshot) (*LocalTaskCorrespondence, error) {
	info := &LocalTaskCorrespondence{
		Lines:      []string{fmt.Sprintf("Next question after completing step %d (including any change already in effect at that point). Question, submission, and review entry numbers come from the selected work ledger as it exists now; they do not indicate what had been received then. Only question envelopes and ledger records are checked; submitted answers are not re-reviewed.", at)},
		Questions:  []LocalTaskCorrespondenceQuestion{},
		WorkDigest: work.Digest,
	}
	_, question, err := taskLocalQuestion(w, state, history, at, prefix)
	if errors.Is(err, noLocalDecision) {
		info.Lines = append(info.Lines, "There is no next question to choose at this point.")
		return info, nil
	}
	if err != nil {
		return nil, err
	}
	info.HasNextQuestion = true
	plain, err := NewResidentOfferForData(question, false)
	if err != nil {
		return nil, err
	}
	withData, err := NewResidentOfferForData(question, true)
	if err != nil {
		return nil, err
	}
	matches, cache, err := matchTaskCorrespondence(ctx, workDir, work, plain, withData)
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		info.Lines = append(info.Lines, "The selected work ledger has no matching original question envelope now; this does not mean no one proposed one.")
		return info, nil
	}
	info.ReviewNotes = map[oh.Ref]LocalTaskReviewNote{}
	for _, match := range matches {
		// ProjectOriginalHistory binds this position to the admitted opening,
		// keeping equal originals in distinct questions and tickets.
		original := work.Log[match.QuestionStep-1].Entry.Question.Material
		offerRef := cache[original]
		item := LocalTaskCorrespondenceQuestion{QuestionRef: match.QuestionRef, QuestionStep: match.QuestionStep,
			OriginalRef: original, OfferRef: offerRef, DataOffer: offerRef == withData.OfferRef,
			Status: match.Status, Submissions: match.Submissions}
		info.Questions = append(info.Questions, item)
		info.appendCorrespondenceLines(work, match, item.DataOffer)
	}
	return info, nil
}

// matchTaskCorrespondence uses already-opened work with the caller's exact
// offers. Its cache compresses repeated originals, not distinct questions.
func matchTaskCorrespondence(ctx context.Context, workDir string, work oh.Snapshot, offers ...ResidentOffer) ([]resident.OriginalMatch, map[oh.Ref]oh.Ref, error) {
	archive, err := resident.Open(workDir)
	if err != nil {
		return nil, nil, invalidResidence()
	}
	cache := map[oh.Ref]oh.Ref{}
	matches, err := resident.ProjectOriginalHistory(ctx, work, func(q oh.Question) (bool, error) {
		contract, err := resident.QuestionContract(q)
		if err != nil || contract != "" || q.Kind != oh.Research || q.Checker != "" || q.MaterialChecker != "" ||
			q.Material == "" || !resident.OnlyMaterial(q) || q.Check[1] != string(q.Material) {
			return false, nil
		}
		if matched, found := cache[q.Material]; found {
			return matched != "", nil
		}
		raw, err := archive.Raw(ctx, q.Material)
		if err != nil {
			return false, err
		}
		original := string(raw)
		for _, expected := range offers {
			if offer, matched := matchedResidentOffer(original, expected); matched {
				cache[q.Material] = offer.OfferRef
				return true, nil
			}
		}
		cache[q.Material] = ""
		return false, nil
	})
	if err != nil {
		return nil, nil, err
	}
	return matches, cache, nil
}

func (info *LocalTaskCorrespondence) appendCorrespondenceLines(work oh.Snapshot, match resident.OriginalMatch, withData bool) {
	form := "three-key question envelope"
	if withData {
		form = "versioned question envelope"
	}
	status := taskCorrespondenceStatus(match.Status)
	info.Lines = append(info.Lines, fmt.Sprintf("Question opened at work-ledger entry %d (%s); current status: %s.", match.QuestionStep, form, status))
	for _, submission := range match.Submissions {
		state := "not the current submission"
		if submission.SameSubmission {
			state = "current submission"
		}
		if !submission.Reviewed {
			state += ", no review record for this submission has been seen"
		}
		info.Lines = append(info.Lines, fmt.Sprintf("Submission at work-ledger entry %d: %s.", submission.SubmissionStep, state))
		for _, review := range submission.Reviews {
			result := taskCorrespondenceVerdict(review.Approved, review.Status)
			line := fmt.Sprintf("Review at entry %d recorded as %s.", review.Step, result)
			note := taskCorrespondenceNote(work, match.Task, submission.Submission, review)
			if note != (LocalTaskReviewNote{}) {
				info.ReviewNotes[review.Ref] = note
			}
			info.Lines = append(info.Lines, line+note.line())
		}
	}
}

func taskCorrespondenceStatus(status oh.Status) string {
	return map[oh.Status]string{oh.NotSubmitted: "not submitted", oh.Pending: "pending review", oh.Failed: "not passed",
		oh.Passed: "passed", oh.Expired: "expired", oh.Blocked: "blocked"}[status]
}

func taskCorrespondenceVerdict(approved bool, status oh.Status) string {
	switch {
	case !approved:
		return "rejected"
	case status == oh.Passed:
		return "passed"
	default:
		return "not passed"
	}
}

func (note LocalTaskReviewNote) line() string {
	switch {
	case note.Hidden:
		return " Reviewer note not shown."
	case note.Excerpt:
		return " Reviewer note excerpt (not a factual finding):" + note.Text
	case note.Text != "":
		return " Reviewer note (not a factual finding):" + note.Text
	default:
		return ""
	}
}

func taskCorrespondenceNote(work oh.Snapshot, task string, ticket oh.Ref, review resident.OriginalReview) LocalTaskReviewNote {
	if review.Step < 1 || review.Step > len(work.Log) {
		return LocalTaskReviewNote{}
	}
	record := work.Log[review.Step-1]
	v := record.Entry.Verification
	if record.Step != review.Step || record.Ref != review.Ref || record.Rejection != "" ||
		record.Entry.Task != task || v == nil || v.Submission != ticket {
		return LocalTaskReviewNote{}
	}
	note, excerpt := residenceProse(v.Reason)
	note = strings.TrimSpace(note)
	// Only an inline prose excerpt, not a serialized object or script.
	if note == "" || len(note) > 320 || strings.ContainsAny(note, "{}[]`") ||
		strings.ContainsFunc(note, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return LocalTaskReviewNote{Hidden: true}
	}
	return LocalTaskReviewNote{Text: note, Excerpt: excerpt}
}
