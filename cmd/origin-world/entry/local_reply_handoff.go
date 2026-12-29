package entry

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/proto/spec"
)

const (
	localReplyRequestFile = "reply-request.json"
	localReplyResultFile  = "reply-result.json"
	localReplyStubKind    = "decision-reply-stub/v1"
	localReplyRequestKind = "decision-reply-request/v1"
	localReplyResultKind  = "decision-reply-result/v1"
	localReplyMetaLimit   = 1024
)

const localReplyRecordedFile = "reply-recorded.json"

var errReplyLocation = bad("Could not verify the original public reply destination; no resubmission was made")

type localReplyStub struct {
	Kind       string `json:"kind"`
	Drop       string `json:"drop"`
	Question   string `json:"question"`
	Answer     string `json:"answer"`
	Generation string `json:"generation"`
	Attempt    string `json:"attempt"`
}

func (stub localReplyStub) ref() string {
	return replyDigest(localReplyRequestKind, stub.Drop, stub.Question, stub.Answer, stub.Generation, stub.Attempt)
}

type localReplyRequest struct {
	Kind       string `json:"kind"`
	Ref        string `json:"ref"`
	Generation string `json:"generation"`
	Attempt    string `json:"attempt"`
}

func (stub localReplyStub) request() localReplyRequest {
	return localReplyRequest{Kind: localReplyRequestKind, Ref: stub.ref(), Generation: stub.Generation, Attempt: stub.Attempt}
}

// LocalReplyResult contains no person, book, locator, raw answer or authority.
// An absent result is unknown, and never authorizes another submission.
type LocalReplyResult struct {
	Kind   string `json:"kind"`
	Ref    string `json:"ref,omitempty"`
	Status string `json:"status"`
	Step   int    `json:"step,omitempty"`
	Notice string `json:"-"` // Human-only observation from this invocation, never a receipt field.
}

const (
	replyRecorded      = "recorded_now"
	replyOldReplyMatch = "prior_reply_match"
	replyOldAction     = "prior_action_match"
	replyRejected      = "rejected"
	replyExpired       = "expired"
	replyMismatch      = "mismatch"
)

func replyDigest(parts ...string) string {
	return string(spec.DigestOf([]byte(strings.Join(parts, "\x00"))))
}

func replyDigestValid(digest string) bool {
	hexText, ok := strings.CutPrefix(digest, "sha256:")
	_, err := hex.DecodeString(hexText)
	return ok && len(hexText) == 64 && strings.ToLower(hexText) == hexText && err == nil
}

const replyAttemptBytes = 16

func validReplyAttempt(attempt string) bool {
	_, err := hex.DecodeString(attempt)
	return len(attempt) == 2*replyAttemptBytes && strings.ToLower(attempt) == attempt && err == nil
}

func replyMeta(data []byte, into any) bool {
	if json.Unmarshal(data, into) != nil {
		return false
	}
	canonical, err := json.Marshal(into)
	return err == nil && bytes.Equal(data, append(canonical, '\n'))
}

func packReplyMeta(value any) []byte {
	// The only callers supply closed wire structs.
	encoded, _ := json.Marshal(value)
	return append(encoded, '\n')
}

func makeReplyStub(dropID string, question, answer []byte, generation, attempt string) localReplyStub {
	return localReplyStub{
		Kind: localReplyStubKind, Drop: replyDigest("reply-drop/v1", dropID),
		Question: string(spec.DigestOf(question)), Answer: string(spec.DigestOf(answer)),
		Generation: replyGeneration(dropID, question, generation), Attempt: attempt,
	}
}

func replyGeneration(dropID string, question []byte, generation string) string {
	return replyDigest("reply-file/v1", dropID, string(spec.DigestOf(question)), generation)
}

func localReplyResult(status, ref string, step int) LocalReplyResult {
	return LocalReplyResult{Kind: localReplyResultKind, Ref: ref, Status: status, Step: step}
}

func sameReplyQuestion(drop, dropID string, want []byte) bool {
	if id, err := localHandoffDropID(drop); err != nil || id != dropID {
		return false
	}
	actual, err := readLocalHandoffFile(drop, localHandoffQuestion, localQuestionLimit+1)
	id, idErr := localHandoffDropID(drop)
	return err == nil && idErr == nil && id == dropID && bytes.Equal(actual, want)
}

// ReplyToLocalHandoff only opens a caller-selected public directory and the
// caller's separate stub. A pre-existing stub only checks; it never reads
// stdin or publishes either an answer or a check request.
func ReplyToLocalHandoff(ctx context.Context, drop, stubFile string, exchange func([]byte) ([]byte, error)) (LocalReplyResult, error) {
	return replyToLocalHandoff(ctx, drop, stubFile, exchange, nil)
}

// ReplyToLocalHandoffPrior is the optional, pre-answer exchange on the same
// public path. An empty selection declines; this branch never makes a stub or
// an answer. When a stub exists, it only returns the ordinary reply check.
func ReplyToLocalHandoffPrior(ctx context.Context, drop, stubFile string, selectPrior func(LocalDecisionPriorQuestion) (string, error)) (LocalReplyResult, error) {
	return replyToLocalHandoff(ctx, drop, stubFile, nil, selectPrior)
}

func replyToLocalHandoff(ctx context.Context, drop, stubFile string, exchange func([]byte) ([]byte, error),
	selectPrior func(LocalDecisionPriorQuestion) (string, error)) (LocalReplyResult, error) {
	drop, stubFile = filepath.FromSlash(drop), filepath.FromSlash(stubFile)
	private := filepath.Dir(stubFile)
	if !filepath.IsAbs(drop) || drop != filepath.Clean(drop) || filepath.Base(drop) != localHandoffPublic ||
		!filepath.IsAbs(stubFile) || stubFile != filepath.Clean(stubFile) || !filepath.IsLocal(filepath.Base(stubFile)) {
		return LocalReplyResult{}, bad("Explicitly select an absolute file path for a private stub outside the original public/ and handoff directories")
	}
	if rel, err := filepath.Rel(filepath.Dir(drop), stubFile); err == nil && filepath.IsLocal(rel) {
		return LocalReplyResult{}, bad("The stub must be outside the host handoff directory")
	}
	if err := ctx.Err(); err != nil {
		return LocalReplyResult{}, err
	}
	id, err := localHandoffDropID(drop)
	if err != nil {
		return LocalReplyResult{}, errReplyLocation
	}
	privateID, err := localHandoffDropID(private)
	if err != nil || privateID == id {
		return LocalReplyResult{}, bad("The stub directory cannot be verified or is not an independent private location")
	}
	raw, err := readLocalHandoffFile(private, filepath.Base(stubFile), localReplyMetaLimit)
	reopening := err == nil
	var stub localReplyStub
	if reopening {
		if !replyMeta(raw, &stub) || stub.Kind != localReplyStubKind || !replyDigestValid(stub.Drop) ||
			!replyDigestValid(stub.Question) || !replyDigestValid(stub.Answer) || !replyDigestValid(stub.Generation) || !validReplyAttempt(stub.Attempt) {
			return LocalReplyResult{}, bad("The private stub is invalid; no resubmission was made")
		}
		if stub.Drop != replyDigest("reply-drop/v1", id) {
			return localReplyResult(replyMismatch, "", 0), nil
		}
	} else if !errors.Is(err, os.ErrNotExist) || exchange == nil && selectPrior == nil {
		return LocalReplyResult{}, bad("Could not verify the private stub; no resubmission was made")
	}
	question, err := readLocalHandoffFile(drop, localHandoffQuestion, localQuestionLimit+1)
	if err != nil || !bytes.HasSuffix(question, []byte{'\n'}) || !utf8.Valid(question) || object(question) != nil ||
		!sameReplyQuestion(drop, id, question) {
		return LocalReplyResult{}, errReplyLocation
	}
	if reopening {
		if stub.Question != string(spec.DigestOf(question)) {
			return localReplyResult(replyMismatch, "", 0), nil
		}
		return checkLocalReply(ctx, drop, id, question, stub)
	}

	if selectPrior != nil {
		stillFirst := func() bool { return unusedPriorReply(drop, private, privateID, stubFile) }
		return LocalReplyResult{}, replyToLocalPrior(ctx, drop, id, stubFile, privateID, question, stillFirst, selectPrior)
	}

	if !replySlotUnused(drop) {
		result := localReplyResult("unknown", "", 0)
		result.Notice = "No private stub was created and no reply was submitted. The original destination already has a verification placeholder or could not be checked; ask the host to check it first. Do not resubmit."
		return result, nil
	}
	reply, err := exchange(question[:len(question)-1])
	if err != nil {
		return LocalReplyResult{}, err
	}
	if len(reply) == 0 || len(reply) > LocalReplyLimit || !utf8.Valid(reply) ||
		bytes.ContainsAny(reply, "\r\n") || object(reply) != nil {
		return LocalReplyResult{}, bad("The response must be one size-limited, single-line UTF-8 JSON object; no reply was submitted")
	}
	if err := ctx.Err(); err != nil {
		return LocalReplyResult{}, err
	}
	publicPin, err := openLocalReplyDirectory(drop, id)
	if err != nil {
		return LocalReplyResult{}, bad("Cannot publish to the original reply destination without overwriting; no reply was submitted")
	}
	defer publicPin.release()
	privatePin, err := openLocalReplyDirectory(private, privateID)
	if err != nil {
		return LocalReplyResult{}, privateReplyPublicationProblem(localReplyPublishNotStaged)
	}
	defer privatePin.release()
	return publishLocalReply(ctx, drop, id, filepath.Base(stubFile), question, reply, publicPin, privatePin)
}

func publishLocalReply(ctx context.Context, drop, id, stubName string,
	question, reply []byte, publicPin, privatePin localReplyDirectory) (LocalReplyResult, error) {
	if !sameReplyQuestion(drop, id, question) {
		return LocalReplyResult{}, errReplyLocation
	}
	temp, generation, err := publicPin.stage(reply)
	if err != nil {
		return LocalReplyResult{}, bad("Could not prepare the reply file; no reply was submitted")
	}
	defer publicPin.remove(temp)
	var attempt [replyAttemptBytes]byte
	if _, err := rand.Read(attempt[:]); err != nil {
		return LocalReplyResult{}, bad("Could not establish the reply linkage; no reply was submitted")
	}
	stub := makeReplyStub(id, question, reply, generation, hex.EncodeToString(attempt[:]))
	if err := privatePin.publish(stubName, packReplyMeta(stub)); err != nil {
		return LocalReplyResult{}, privateReplyPublicationProblem(err)
	}
	unknown := localReplyResult("unknown", stub.ref(), 0)
	if ctx.Err() != nil || !sameReplyQuestion(drop, id, question) || !replySlotUnused(drop) {
		unknown.Notice = unpostedReplyNotice
		return unknown, nil
	}
	if err := publicPin.rename(temp, localHandoffAnswer); err != nil {
		unknown.Notice = unconfirmedReplyPublicationNotice(err)
		return unknown, nil
	}
	// Only this invocation, after its own successful no-replace publication,
	// can send this attempt's check request. A reopened stub cannot do so.
	requestConfirmed := false
	if ctx.Err() == nil && replySlotUnused(drop) && matchesPublishedReply(drop, id, question, stub) {
		requestConfirmed = publicPin.publish(localReplyRequestFile, packReplyMeta(stub.request())) == nil
	}
	result, err := checkLocalReply(ctx, drop, id, question, stub)
	switch {
	case !requestConfirmed && !isTerminalReplyStatus(result.Status):
		result.Notice = "The reply was submitted, but the verification request was not confirmed. Keep the original stub for checking only and ask the host to verify; do not resubmit or send another request."
	case requestConfirmed && result.Status == "unknown":
		result.Notice = "The reply was submitted and the verification request was sent, but the acknowledgment cannot yet be verified. Keep the original stub for checking only; do not resubmit."
	}
	return result, err
}

func privateReplyPublicationProblem(err error) error {
	switch err {
	case localReplyPublishNotStaged:
		return bad("No private stub was created and no reply was submitted. Both the private location and public reply destination must support atomic no-clobber publication and confirm that the file was saved. After confirming the original destination is still empty, you may choose a new file in an eligible existing private directory.")
	case localReplyPublishUnsupported:
		return bad("The selected private location does not support no-clobber publication; no private stub was created and no reply was submitted. After confirming the original destination is still empty, choose a new file in an approved local Linux private directory that supports no-clobber publication. In WSL, you may use your own home directory inside the distribution rather than merely choosing another filename on a mapped drive. The original public reply destination must also support safe publication; if it does not, ask the host to open an approved reply destination. Do not copy the question yourself.")
	case localReplyPublishOccupied:
		return bad("A file already exists at the private stub path; no reply was submitted. Do not overwrite it or claim an unknown file as your stub; ask the host to check the original location.")
	default:
		return bad("A private stub may have been left behind; no reply was submitted. Do not change, delete, or claim an existing file as yours; ask the host to check the original location.")
	}
}

const unpostedReplyNotice = "A private stub was created, but no reply was submitted. Keep the original stub and ask the host to check the original location; do not resubmit."

func unconfirmedReplyPublicationNotice(err error) string {
	switch err {
	case localReplyPublishOccupied:
		return unpostedReplyNotice
	case localReplyPublishUnsupported:
		return "The original public reply destination does not support no-clobber publication, so no reply was submitted. Keep the original stub; ask the host to check and decide whether to open another approved reply destination that supports safe publication. Do not resubmit or copy the question yourself."
	case localReplyPublishSyncUnknown:
		return "The reply was placed at the original destination, but persistence was not confirmed; no verification request was sent. Keep the original stub for checking only and ask the host to verify; do not resubmit."
	default:
		return "The reply may have been submitted, but no verification request was sent. Keep the original stub for checking only and ask the host to verify; do not resubmit."
	}
}

func replySlotUnused(drop string) bool {
	for _, name := range []string{localReplyRequestFile, localReplyResultFile, localReplyRecordedFile} {
		if _, err := os.Lstat(filepath.Join(drop, name)); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

func checkLocalReply(ctx context.Context, drop, dropID string, question []byte, stub localReplyStub) (LocalReplyResult, error) {
	ref := stub.ref()
	unknown := localReplyResult("unknown", ref, 0)
	if ctx.Err() != nil || !sameReplyQuestion(drop, dropID, question) {
		return unknown, nil
	}
	request, err := readLocalReplyProof(drop, localReplyRequestFile)
	if err != nil || !bytes.Equal(request.raw, packReplyMeta(stub.request())) {
		return unknown, nil
	}
	primary, err := readLocalReplyProof(drop, localReplyResultFile)
	if err == nil {
		// A private decision is not a public timeline step. Never accept
		// an ordinary receipt in its place or use it for an ordinary question.
		if isPrivateInvitation(question) {
			var sealed LocalReplyResult
			if replyMeta(primary.raw, &sealed) && sealed == localReplyResult(privateSealed, ref, 0) &&
				matchesPublishedReply(drop, dropID, question, stub) && primary.stillAt(drop, localReplyResultFile) &&
				request.stillAt(drop, localReplyRequestFile) && ctx.Err() == nil {
				return sealed, nil
			}
			return unknown, nil
		}
		result, ok := parseLocalReplyResult(primary.raw, ref)
		if !ok || !sameReplyQuestion(drop, dropID, question) {
			return unknown, nil
		}
		if isPriorReplyMatch(result.Status) {
			observed, readErr := readLocalHandoffFile(drop, localReplyRecordedFile, localReplyMetaLimit)
			recorded, valid := parseLocalReplyResult(observed, ref)
			if readErr == nil && valid && recorded.Status == replyRecorded && recorded.Step == result.Step &&
				primary.stillAt(drop, localReplyResultFile) && request.stillAt(drop, localReplyRequestFile) &&
				sameReplyQuestion(drop, dropID, question) && ctx.Err() == nil {
				return recorded, nil
			}
		}
		return result, nil
	}
	if errors.Is(err, os.ErrNotExist) && matchesPublishedReply(drop, dropID, question, stub) {
		return localReplyResult("awaiting_receipt", ref, 0), nil
	}
	return unknown, nil
}

type localReplyProof struct {
	raw        []byte
	generation string
}

func readLocalReplyProof(drop, name string) (localReplyProof, error) {
	raw, generation, err := readLocalHandoffFileSnapshot(drop, name, localReplyMetaLimit, true, nil)
	return localReplyProof{raw: raw, generation: generation}, err
}

func (proof localReplyProof) stillAt(drop, name string) bool {
	raw, _, err := readLocalHandoffFileSnapshot(drop, name, localReplyMetaLimit, true,
		func(generation string) bool { return proof.generation == generation })
	return err == nil && bytes.Equal(raw, proof.raw)
}

func parseLocalReplyResult(raw []byte, ref string) (LocalReplyResult, bool) {
	var result LocalReplyResult
	ok := replyMeta(raw, &result) && result.Kind == localReplyResultKind && result.Ref == ref &&
		result.Step > 0 && isTerminalReplyStatus(result.Status)
	return result, ok
}

func isPriorReplyMatch(status string) bool {
	return status == replyOldReplyMatch || status == replyOldAction
}

func matchesPublishedReply(drop, dropID string, question []byte, stub localReplyStub) bool {
	answer, generation, err := readLocalHandoffFileSnapshot(drop, localHandoffAnswer, LocalReplyLimit+2, true,
		func(generation string) bool {
			return stub.Generation == replyGeneration(dropID, question, generation)
		})
	return err == nil && generation != "" && makeReplyStub(dropID, question, answer, generation, stub.Attempt) == stub &&
		sameReplyQuestion(drop, dropID, question)
}

func isTerminalReplyStatus(status string) bool {
	switch status {
	case replyRecorded, replyOldReplyMatch, replyOldAction, replyRejected, replyExpired, replyMismatch:
		return true
	}
	return false
}
