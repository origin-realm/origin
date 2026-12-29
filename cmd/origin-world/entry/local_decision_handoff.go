package entry

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/worldpack/timeline"
)

const (
	localHandoffPublic   = "public"
	localHandoffReady    = "ready"
	localHandoffBinding  = "binding"
	localHandoffQuestion = "question.json"
	localHandoffAnswer   = "decision.json"
	localHandoffVersion  = "decision-handoff/v1"
)

// ErrLocalHandoffAnswerMissing means the verified, still-pending handoff has
// no published reply. It keeps the existing invalid problem and message.
var ErrLocalHandoffAnswerMissing = bad("decision.json has not been delivered yet")

var errLocalReplyRequest = bad("Could not verify the same answer request; nothing was submitted")

// DeferLocalDecisionHandoff publishes an existing seat question to a fresh,
// explicitly selected local directory. The ready marker is created last.
func (e Engine) DeferLocalDecisionHandoff(ctx context.Context, world, history string, at int, selection string) error {
	return e.deferLocalDecisionHandoff(ctx, world, history, at, selection, false)
}

// DeferShareableLocalDecisionHandoff lets the original question holder opt in
// later. It publishes a reference, not permission to relay the question.
func (e Engine) DeferShareableLocalDecisionHandoff(ctx context.Context, world, history string, at int, selection string) error {
	if e.Worlds != nil || len(e.installedWorlds) == 0 {
		return bad("Question handoff only supports an installed local deferred-response seat")
	}
	return e.deferLocalDecisionHandoff(ctx, world, history, at, selection, true)
}

func (e Engine) deferLocalDecisionHandoff(ctx context.Context, world, history string, at int, selection string, shareable bool) error {
	dir, err := e.localHandoffPath(selection)
	if err != nil {
		return err
	}
	return e.DeferLocalDecision(ctx, world, history, at, func(public []byte, mark string) error {
		if err := timeline.CheckPortableDirectory(filepath.Dir(dir)); err != nil {
			return err
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			if errors.Is(err, os.ErrExist) {
				return bad("Host handoff directory already exists; choose a new directory")
			}
			return err
		}
		drop := filepath.Join(dir, localHandoffPublic)
		if err := os.Mkdir(drop, 0700); err != nil {
			return err
		}
		dropID, err := localHandoffDropID(drop)
		if err != nil {
			return err
		}
		if err := writeLocalHandoffFile(drop, localHandoffQuestion, append(public, '\n')); err != nil {
			return err
		}
		if err := writeLocalHandoffFile(dir, localHandoffBinding, localHandoffBindingWire(mark, dropID)); err != nil {
			return err
		}
		if shareable {
			ref := localHandoffQuestionRef(mark, dropID)
			if err := writeLocalHandoffFile(drop, localHandoffQuestionRefFile, []byte(ref+"\n")); err != nil {
				return err
			}
		}
		if identity, err := localHandoffDropID(drop); err != nil || identity != dropID {
			return bad("Host handoff answer slot has changed")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return os.Mkdir(filepath.Join(dir, localHandoffReady), 0700)
	})
}

// ReceiveLocalDecisionHandoff is only a different local reply transport. The
// existing binding check and old-step readback precede any public-file access.
func (e Engine) ReceiveLocalDecisionHandoff(ctx context.Context, world, history string, at int, selection string) error {
	return e.receiveLocalDecisionHandoff(ctx, world, history, at, selection, false)
}

// ReceiveLocalDecisionHandoffWithReceipt only admits a reply from a matching,
// explicit check request at the original drop. A readback is not a new commit.
func (e Engine) ReceiveLocalDecisionHandoffWithReceipt(ctx context.Context, world, history string, at int, selection string) error {
	return e.receiveLocalDecisionHandoff(ctx, world, history, at, selection, true)
}

func (e Engine) receiveLocalDecisionHandoff(ctx context.Context, world, history string, at int, selection string, withReceipt bool) error {
	program, err := e.selectProgram(world)
	if err != nil || e.localDecisionBindingSeat(program.seat) == "" {
		return bad("Host handoff supports only the built-in local deferred-response seat")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := e.localHandoffPath(selection)
	if err != nil {
		return err
	}
	if err := timeline.CheckPortableDirectory(filepath.Join(dir, localHandoffReady)); err != nil {
		return bad("Host handoff is not fully published")
	}
	binding, err := readLocalHandoffFile(dir, localHandoffBinding, 256)
	if err != nil {
		return err
	}
	parts := strings.Split(string(binding), "\n")
	if len(parts) != 4 || parts[0] != localHandoffVersion || parts[2] == "" || parts[3] != "" {
		return bad("Invalid host handoff token")
	}
	drop := filepath.Join(dir, localHandoffPublic)
	var receipt *localHandoffReceipt
	if withReceipt {
		receipt = &localHandoffReceipt{drop: drop, dropID: parts[2], step: at + 1}
	}
	err = e.resumeLocalDecisionObserved(ctx, world, history, at, parts[1], func(public []byte) ([]byte, error) {
		return readLocalHandoffAnswer(ctx, drop, parts[2], public, receipt)
	}, &program, receipt)
	if receipt != nil {
		receipt.publish(ctx)
	}
	return err
}

func (e Engine) localHandoffPath(selection string) (string, error) {
	dir := filepath.FromSlash(selection)
	if !filepath.IsAbs(dir) || dir != filepath.Clean(dir) || !filepath.IsLocal(filepath.Base(dir)) {
		return "", bad("Host handoff requires an explicitly selected ordinary local absolute directory")
	}
	root, err := filepath.Abs(e.Root)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(root, dir); err == nil && filepath.IsLocal(rel) {
		return "", bad("Host handoff directory must be outside the original ledger library")
	}
	return dir, nil
}

func localHandoffDropID(dir string) (string, error) {
	if err := timeline.CheckPortableDirectory(dir); err != nil {
		return "", err
	}
	_, identity, err := captureLocalBook(dir, true)
	return identity, err
}

func readLocalHandoffAnswer(ctx context.Context, drop, dropID string, public []byte, receipt *localHandoffReceipt) ([]byte, error) {
	if identity, err := localHandoffDropID(drop); err != nil || identity != dropID {
		return nil, bad("Host handoff answer slot has changed")
	}
	question, err := readLocalHandoffFile(drop, localHandoffQuestion, len(public)+1)
	if err != nil {
		return nil, err
	}
	if len(question) != len(public)+1 || question[len(public)] != '\n' || !bytes.Equal(question[:len(public)], public) {
		return nil, bad("The public original question in the host handoff has changed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var request localReplyRequest
	var permit func(string) bool
	if receipt != nil {
		var ok bool
		request, ok = receipt.request()
		if !ok {
			return nil, errLocalReplyRequest
		}
		permit = func(generation string) bool {
			return request.Generation == replyGeneration(dropID, question, generation)
		}
	}
	answer, generation, err := readLocalHandoffFileSnapshot(drop, localHandoffAnswer, LocalReplyLimit+2, receipt != nil, permit)
	if err != nil && receipt != nil {
		return nil, errLocalReplyRequest
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrLocalHandoffAnswerMissing
	}
	if err != nil {
		return nil, err
	}
	if identity, err := localHandoffDropID(drop); err != nil || identity != dropID {
		return nil, bad("Host handoff answer slot has changed")
	}
	if receipt != nil && !receipt.capture(question, answer, generation, request) {
		return nil, errLocalReplyRequest
	}
	if bytes.HasSuffix(answer, []byte{'\n'}) {
		answer = bytes.TrimSuffix(answer[:len(answer)-1], []byte{'\r'})
	}
	if len(answer) == 0 || len(answer) > LocalReplyLimit || bytes.ContainsAny(answer, "\r\n") {
		return nil, bad("Host handoff accepts only one size-limited, single-line JSON response")
	}
	return answer, nil
}

func writeLocalHandoffFile(dir, name string, data []byte) error {
	file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Close())
}

func readLocalHandoffFile(dir, name string, limit int) ([]byte, error) {
	body, _, err := readLocalHandoffFileSnapshot(dir, name, limit, false, nil)
	return body, err
}

func readLocalHandoffFileSnapshot(dir, name string, limit int, identify bool, permit func(string) bool) ([]byte, string, error) {
	file, err := timeline.OpenPortableFile(dir, name)
	if err != nil {
		return nil, "", err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return nil, "", err
	}
	var generation string
	if identify {
		// An opaque generation lets an explicit old check refuse a changed
		// file before reading its body. Normal handoff never needs this.
		generation, _ = localPhysicalIdentity(file, before)
	}
	if permit != nil && (generation == "" || !permit(generation)) {
		return nil, "", errReplyLocation
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > limit {
		return nil, "", bad("Host handoff file exceeds the size limit")
	}
	after, err := file.Stat()
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) != before.Size() || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return nil, "", bad("Host handoff file is not yet complete and stable")
	}
	return data, generation, timeline.RecheckPortableFile(file)
}
