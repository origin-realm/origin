package entry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/worldpack/timeline"
)

const (
	localHandoffQuestionRefFile = "question-ref"
	localHandoffPriorTakeFile   = "take-prior-question"
)

// LocalDecisionPriorQuestion is a description of an older question, never a
// current question, recommendation, answer or evidence that anyone read it.
type LocalDecisionPriorQuestion struct {
	Kind         string `json:"kind"`
	Status       string `json:"status"`
	Subject      string `json:"subject"`
	Seat         string `json:"seat"`
	Source       string `json:"source"`
	At           int    `json:"at"`
	Ref          string `json:"ref"`
	Notice       string `json:"notice"`
	QuestionLine string `json:"question_line,omitempty"`
}

type localDecisionHandoffCut struct {
	public                       []byte
	mark, seat, physical, digest string
}

type localDecisionHandoffRead struct {
	head   int
	reader *timeline.Session
	cut    localDecisionHandoffCut
}

type localDecisionHandoffDrop struct {
	path, id string
}

// ReadLocalDecisionPriorQuestion describes or provides one explicitly routed
// prior handoff. Neither mode participates in the ordinary reply transport.
func (e Engine) ReadLocalDecisionPriorQuestion(ctx context.Context, world, history string, at int, from, to string, take bool) (LocalDecisionPriorQuestion, error) {
	return e.routeLocalDecisionPriorQuestion(ctx, world, history, at, from, to, take, false)
}

// DeliverLocalDecisionPriorQuestion uses the same verified route but keeps
// the old question on the recipient's selected public drop, never in its result.
func (e Engine) DeliverLocalDecisionPriorQuestion(ctx context.Context, world, history string, at int, from, to string, take bool) (LocalDecisionPriorQuestion, error) {
	return e.routeLocalDecisionPriorQuestion(ctx, world, history, at, from, to, take, true)
}

func (e Engine) routeLocalDecisionPriorQuestion(ctx context.Context, world, history string, at int, from, to string, take, toReply bool) (LocalDecisionPriorQuestion, error) {
	var result LocalDecisionPriorQuestion
	if e.Worlds != nil || len(e.installedWorlds) == 0 || at < 1 {
		return result, bad("Claiming a carried-over question requires the installed local deferred-answer seat and the immediately preceding step")
	}
	// Use the normal selected seat, native verification and question
	// projection for both cuts. The entire verified book must agree, not
	// merely the step counts or the public bytes at either boundary.
	read := localDecisionHandoffRead{head: at}
	binding := localDecisionBinding{handoffRead: &read}
	prior, err := e.readLocalDecisionHandoffCut(ctx, world, history, at-1, &binding)
	if err != nil {
		return result, err
	}
	current, err := e.readLocalDecisionHandoffCut(ctx, world, history, at, &binding)
	if err != nil {
		return result, err
	}
	if prior.seat != current.seat || prior.physical != current.physical || prior.digest != current.digest {
		return result, staleLocalHead
	}

	source, err := e.checkLocalDecisionHandoffDrop(from, prior)
	if err != nil {
		return result, err
	}
	destination, err := e.checkLocalDecisionHandoffDrop(to, current)
	if err != nil {
		return result, err
	}
	if source.id == destination.id {
		return result, bad("The previous question and the current question cannot use the same reply destination")
	}
	sourceRef := localHandoffQuestionRef(prior.mark, source.id)
	priorWire := append(prior.public, '\n')
	if err := checkLocalPriorLeave(source.path, sourceRef, priorWire); err != nil {
		return result, err
	}

	ref := localHandoffRef("take-prior-question/v1", sourceRef, current.mark, destination.id)
	result = LocalDecisionPriorQuestion{
		Kind: "prior-decision-question/v1", Status: "available",
		Subject: "previous-question-holder", Seat: prior.seat,
		Source: "voluntary-exact-copy", At: at - 1, Ref: ref,
		Notice: "The original question left by the previous question holder, as it was then—not the current question or a recommendation.",
	}
	checkLatest := func() error {
		if !source.unchanged() || !destination.unchanged() {
			return bad("Host handoff answer slot has changed")
		}
		latest, err := e.readLocalDecisionHandoffCut(ctx, world, history, at, &binding)
		if err != nil {
			return err
		}
		if latest.mark != current.mark || latest.physical != current.physical || latest.digest != current.digest ||
			!source.unchanged() || !destination.unchanged() {
			return staleLocalHead
		}
		return nil
	}
	if toReply {
		recheck := func() error {
			oldDrop, err := e.checkLocalDecisionHandoffDrop(from, prior)
			if err != nil {
				return err
			}
			newDrop, err := e.checkLocalDecisionHandoffDrop(to, current)
			if err != nil {
				return err
			}
			if oldDrop != source || newDrop != destination {
				return bad("Host handoff answer slot has changed")
			}
			if err := checkLocalPriorLeave(source.path, sourceRef, priorWire); err != nil {
				return err
			}
			return checkLatest()
		}
		// The legacy reference binds physical drops; direct delivery also
		// binds the selected source path so moving a whole drop is not
		// permission to deliver from another address.
		result.Ref = localHandoffRef("prior-question-route/v1", ref, source.path)
		currentWire := append(current.public, '\n')
		return deliverLocalPriorToReply(destination, result, currentWire, priorWire, take, recheck)
	}

	if take {
		if err := checkLocalPriorTake(destination.path, ref); errors.Is(err, os.ErrNotExist) {
			return LocalDecisionPriorQuestion{}, bad("The current question holder did not explicitly choose to claim the previous question")
		} else if err != nil {
			return LocalDecisionPriorQuestion{}, err
		}
	}
	if err := checkLatest(); err != nil {
		return LocalDecisionPriorQuestion{}, err
	}
	if take {
		result.Status = "provided"
		result.QuestionLine = string(priorWire)
	}
	return result, nil
}

func checkLocalPriorLeave(drop, ref string, priorWire []byte) error {
	publishedRef, err := readLocalHandoffFile(drop, localHandoffQuestionRefFile, len(ref)+1)
	if errors.Is(err, os.ErrNotExist) {
		return bad("The original handoff did not allow voluntarily leaving a question")
	}
	if err != nil {
		return err
	}
	if string(publishedRef) != ref+"\n" {
		return bad("The previous handoff question ID has changed")
	}
	left, err := readLocalHandoffFile(drop, "leave-"+ref+".json", len(priorWire))
	if errors.Is(err, os.ErrNotExist) {
		return bad("The previous question holder did not voluntarily leave the question")
	}
	if err != nil {
		return err
	}
	if !bytes.Equal(left, priorWire) {
		return bad("Voluntarily leaving a question does not make it the original question that was publicly shown at the time")
	}
	return nil
}

func checkLocalPriorTake(drop, ref string) error {
	request, err := readLocalHandoffFile(drop, localHandoffPriorTakeFile, len(ref)+1)
	if err != nil {
		return err
	}
	if string(request) != ref+"\n" {
		return bad("The explicit claim for this question does not match this previous question")
	}
	return nil
}

func (e Engine) readLocalDecisionHandoffCut(ctx context.Context, world, history string, at int, binding *localDecisionBinding) (localDecisionHandoffCut, error) {
	if err := e.decideLocal(ctx, world, history, &at, nil, nil, nil, binding); err != nil {
		return localDecisionHandoffCut{}, err
	}
	return binding.handoffRead.cut, nil
}

func (e Engine) checkLocalDecisionHandoffDrop(selection string, cut localDecisionHandoffCut) (localDecisionHandoffDrop, error) {
	dir, err := e.localHandoffPath(selection)
	if err != nil {
		return localDecisionHandoffDrop{}, err
	}
	if err := timeline.CheckPortableDirectory(filepath.Join(dir, localHandoffReady)); err != nil {
		return localDecisionHandoffDrop{}, bad("Host handoff is not fully published")
	}
	drop := localDecisionHandoffDrop{path: filepath.Join(dir, localHandoffPublic)}
	drop.id, err = localHandoffDropID(drop.path)
	if err != nil {
		return localDecisionHandoffDrop{}, err
	}
	expectedBinding := localHandoffBindingWire(cut.mark, drop.id)
	binding, err := readLocalHandoffFile(dir, localHandoffBinding, 256)
	if err != nil {
		return localDecisionHandoffDrop{}, err
	}
	if !bytes.Equal(binding, expectedBinding) {
		return localDecisionHandoffDrop{}, bad("The host handoff does not match the original ledger, question step, or reply destination")
	}
	expectedQuestion := append(cut.public, '\n')
	question, err := readLocalHandoffFile(drop.path, localHandoffQuestion, len(expectedQuestion))
	if err != nil {
		return localDecisionHandoffDrop{}, err
	}
	if !bytes.Equal(question, expectedQuestion) {
		return localDecisionHandoffDrop{}, bad("The public original question in the host handoff has changed")
	}
	if !drop.unchanged() {
		return localDecisionHandoffDrop{}, bad("Host handoff answer slot has changed")
	}
	return drop, nil
}

func (drop localDecisionHandoffDrop) unchanged() bool {
	id, err := localHandoffDropID(drop.path)
	return err == nil && id == drop.id
}

func localHandoffBindingWire(mark, dropID string) []byte {
	return []byte(localHandoffVersion + "\n" + mark + "\n" + dropID + "\n")
}

func localHandoffQuestionRef(mark, dropID string) string {
	return localHandoffRef("leave-question/v1", mark, dropID)
}

// These public references distinguish physical handoffs, not identities;
// possession of a reference alone does not constitute consent.
func localHandoffRef(domain string, fields ...string) string {
	data := domain + "\x00" + strings.Join(fields, "\x00")
	digest := sha256.Sum256([]byte(data))
	return hex.EncodeToString(digest[:])
}
