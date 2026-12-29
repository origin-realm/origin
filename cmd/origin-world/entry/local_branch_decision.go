package entry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/worldpack/timeline"
)

// LocalBranchOffer is delivered once to a trusted local host. Only Public
// belongs in a decision source's input. The mark admits an already-held reply
// via the ordinary local resume door; it does not request another answer.
type LocalBranchOffer struct {
	Public     []byte
	At         int
	ResumeMark string
}

type branchDecisionClaim struct {
	At     int    `json:"at"`
	Prefix string `json:"parent_prefix"`
	Public string `json:"question_sha256"`
	Mark   string `json:"resume_mark"`
}

type branchDecisionPlan struct {
	Parent string `json:"parent"`
	At     int    `json:"at"`
	Prefix string `json:"parent_prefix"`
	Seat   string `json:"seat"`
	Public string `json:"question_sha256"`
}

// DecideLocalBranch writes a no-change native branch, reserves its first
// question, and admits one reply through the installed seat. A sibling can
// reuse its verified cut and full question, never its reply or private mark.
func (e Engine) DecideLocalBranch(ctx context.Context, world, parent, child, sameCut string, at *int, exchange func(LocalBranchOffer) ([]byte, error)) (LocalDecisionOutcome, error) {
	var outcome LocalDecisionOutcome
	if e.Root == "" || !valid(world) || !valid(parent) || !valid(child) || child == parent || exchange == nil ||
		sameCut != "" && (!valid(sameCut) || sameCut == parent || sameCut == child) {
		return outcome, bad("Choose an existing parent and a distinct, new decision branch in the installed world")
	}
	if err := ctx.Err(); err != nil {
		return outcome, err
	}
	var err error
	e.Root, err = filepath.Abs(e.Root)
	if err != nil {
		return outcome, err
	}
	program, err := e.selectProgram(world)
	if err != nil {
		return outcome, err
	}
	if e.Worlds != nil || !program.seat.NativeRecord || e.localDecisionBindingSeat(program.seat) == "" {
		return outcome, bad("This installed world has no compatible native decision seat")
	}
	for _, name := range []string{parent, child, sameCut} {
		if name != "" {
			if err := cleanPath(e.Root, world, name); err != nil {
				return outcome, err
			}
		}
	}
	childDir := filepath.Join(e.Root, world, child)
	if err := cleanPath(filepath.Dir(childDir), ".control", child); err != nil {
		return outcome, err
	}
	plan, err := readBranchDecisionPlan(childDir)
	if err != nil {
		return outcome, err
	}
	_, statErr := os.Lstat(childDir)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return outcome, statErr
	}
	if plan == nil && statErr == nil {
		return outcome, bad("That history already exists without this operation's untouched preparation; do not reissue the question")
	}
	if plan != nil {
		if err := requireUnaskedBranch(childDir, plan.At); err != nil {
			return outcome, err
		}
		if at == nil && sameCut == "" {
			at = &plan.At // Follow the original preparation, not an advanced parent head.
		}
	}
	reader := program.newReader()
	point, prior, err := e.branchDecisionPoint(reader, world, parent, sameCut, at)
	if err != nil {
		return outcome, err
	}
	if point.at >= program.world.Steps {
		return outcome, noLocalDecision
	}
	parentDir := filepath.Join(e.Root, world, parent)
	preview, err := reader.PreviewBranchAt(parentDir, point.at, []byte("{}"))
	if err != nil {
		return outcome, err
	}
	if preview.Prefix != point.prefix || !bytes.Equal(preview.Before, preview.After) {
		return outcome, bad("The selected parent cut or state changed; no question was prepared")
	}
	question, err := program.seat.Question(point.at+1, preview.After)
	if err != nil {
		return outcome, err
	}
	public, err := json.Marshal(question.Question)
	if err != nil {
		return outcome, err
	}
	if len(public) > localQuestionLimit {
		return outcome, bad("The seat question exceeds the size limit; no question was prepared")
	}
	prepared := branchDecisionPlan{parent, point.at, point.prefix, program.seat.Binding, branchQuestionDigest(public)}
	if prior != nil && (prior.Public != prepared.Public || !e.sameBranchDecisionReference(reader, world, sameCut, prepared.Seat, *prior, public)) {
		return outcome, bad("The complete seat question or the original reference no longer matches; no question was prepared")
	}
	if plan != nil && *plan != prepared {
		return outcome, bad("This name already reserved a different parent cut or question; nothing was issued")
	}
	if plan == nil {
		if err := requireUnaskedBranch(childDir, prepared.At); err != nil {
			return outcome, err
		}
		name := branchDecisionPlanPath(childDir)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return outcome, err
		}
		if err := writeBranchDecisionRecord(name, prepared); err != nil {
			return outcome, err
		}
	}
	if errors.Is(statErr, os.ErrNotExist) {
		seen, err := json.Marshal(point.seen)
		if err != nil {
			return outcome, err
		}
		request := Request{World: world, History: parent, Name: child, At: &point.at, SeenParent: seen}
		if err := e.Do(ctx, "fork", request, func(Row) error { return nil }); err != nil {
			return outcome, err
		}
	}
	pair, err := reader.VerifyDirectPair(childDir, parent, point.at)
	if err != nil {
		return outcome, err
	}
	if pair.ForkDigest != point.prefix || pair.Child.Head != point.at || !bytes.Equal(pair.Parent.State, pair.Child.State) {
		return outcome, bad("The child does not preserve the selected parent cut and its exact state; no question was sent")
	}
	var offer LocalBranchOffer
	prefetch := &localDecisionBinding{selected: &program, branchPreparation: &prepared,
		publish: func(public []byte, mark string) error {
			offer = LocalBranchOffer{Public: public, At: point.at, ResumeMark: mark}
			return nil
		},
	}
	err = e.decideLocal(ctx, world, child, &point.at, nil, nil, nil, prefetch)
	if err != nil {
		return outcome, err
	}
	if !bytes.Equal(public, offer.Public) {
		return outcome, bad("The child did not produce the prepared question; no question was sent. The same branch name can continue only with the original question and cut")
	}
	claim := branchDecisionClaim{point.at, point.prefix, prepared.Public, offer.ResumeMark}
	binding := &localDecisionBinding{want: claim.Mark, selected: &program, branchPreparation: &prepared}
	err = e.decideLocalWithOutcome(ctx, world, child, &point.at, func(public []byte) ([]byte, error) {
		if !bytes.Equal(public, offer.Public) {
			return nil, staleLocalHead
		}
		// Last local gate before the question can leave the host. A competing
		// exchange may see the same cut, but only one can claim this file.
		if err := writeBranchDecisionRecord(branchDecisionClaimPath(childDir, prepared.At), claim); err != nil {
			return nil, err
		}
		return exchange(offer)
	}, nil, nil, binding, &outcome, nil)
	return outcome, err
}

func (e Engine) sameBranchDecisionReference(reader *timeline.Session, world, history, seat string, prior branchDecisionClaim, public []byte) bool {
	dir := filepath.Join(e.Root, world, history)
	original, physical, err := captureLocalBook(dir, true)
	if err != nil {
		return false
	}
	_, prefix, err := reader.VerifyPrefix(dir, prior.At)
	return err == nil && localSameBook(dir, original) == nil &&
		localDecisionMark(e.Root, world, history, physical, seat, prior.At, prefix, public) == prior.Mark
}

type branchDecisionPoint struct {
	at     int
	prefix string
	seen   seenParentWitness
}

func (e Engine) branchDecisionPoint(reader *timeline.Session, world, parent, sameCut string, at *int) (branchDecisionPoint, *branchDecisionClaim, error) {
	if sameCut == "" {
		dir := filepath.Join(e.Root, world, parent)
		if at == nil {
			verified, err := reader.Verify(dir)
			if err != nil {
				return branchDecisionPoint{}, nil, err
			}
			head := len(verified.States) - 1
			return branchDecisionPoint{head, verified.Digest, seenParentWitness{head, verified.Digest}}, nil, nil
		}
		verified, prefix, err := reader.VerifyPrefix(dir, *at)
		return branchDecisionPoint{*at, prefix, seenParentWitness{len(verified.States) - 1, verified.Digest}}, nil, err
	}
	dir := filepath.Join(e.Root, world, sameCut)
	reference, err := reader.Verify(dir)
	if err != nil {
		return branchDecisionPoint{}, nil, err
	}
	cut := reference.ForkAt
	if cut < 0 || at != nil && cut != *at {
		return branchDecisionPoint{}, nil, bad("The reference must be a decision branch at the selected cut")
	}
	pair, err := reader.VerifyDirectPair(dir, parent, cut)
	if err != nil {
		return branchDecisionPoint{}, nil, err
	}
	prior, err := readBranchDecisionClaim(dir, cut)
	if err != nil {
		return branchDecisionPoint{}, nil, err
	}
	if prior == nil || pair.ForkAt != cut || pair.ForkDigest != prior.Prefix || !bytes.Equal(pair.Parent.State, pair.Child.State) {
		return branchDecisionPoint{}, nil, bad("The reference has no checked question from an unchanged cut of this parent")
	}
	return branchDecisionPoint{cut, pair.ForkDigest, seenParentWitness{pair.Parent.Head, pair.Parent.Digest}}, prior, nil
}

func branchDecisionClaimPath(dir string, at int) string {
	return meta(dir, fmt.Sprintf("decision-branch-%d.private", at))
}

func branchDecisionPlanPath(dir string) string { return meta(dir, "decision-branch-prepared.private") }

func branchQuestionDigest(public []byte) string { return fmt.Sprintf("%x", sha256.Sum256(public)) }

func writeBranchDecisionRecord(name string, record any) error {
	parent := filepath.Dir(name)
	if err := timeline.CheckPortableDirectory(parent); err != nil {
		return err
	}
	file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := errors.Join(json.NewEncoder(file).Encode(record), file.Sync(), file.Close()); err != nil {
		return err
	}
	return errors.Join(syncForecastDirectory(parent), syncForecastDirectory(filepath.Dir(parent)))
}

func readBranchDecisionRecord(name string, record any) (bool, error) {
	if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	file, err := timeline.OpenPortableFile(filepath.Dir(name), filepath.Base(name))
	if err != nil {
		return false, err
	}
	defer file.Close()
	const limit = 1024
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return false, err
	}
	if len(raw) > limit || object(raw) != nil || strict(raw, record) != nil || timeline.RecheckPortableFile(file) != nil {
		return false, bad("This branch has incomplete decision custody; inspect its history and do not reissue the question")
	}
	return true, nil
}

func readBranchDecisionPlan(dir string) (*branchDecisionPlan, error) {
	var plan branchDecisionPlan
	present, err := readBranchDecisionRecord(branchDecisionPlanPath(dir), &plan)
	if err != nil || !present {
		return nil, err
	}
	if !valid(plan.Parent) || plan.At < 0 || !nativeRootPattern.MatchString(plan.Prefix) ||
		plan.Seat == "" || len(plan.Public) != sha256.Size*2 {
		return nil, bad("This branch has incomplete decision preparation; inspect its history and do not reissue the question")
	}
	return &plan, nil
}

func readBranchDecisionClaim(dir string, at int) (*branchDecisionClaim, error) {
	var claim branchDecisionClaim
	present, err := readBranchDecisionRecord(branchDecisionClaimPath(dir, at), &claim)
	if err != nil || !present {
		return nil, err
	}
	if claim.At != at || !nativeRootPattern.MatchString(claim.Prefix) || len(claim.Public) != sha256.Size*2 || claim.Mark == "" {
		return nil, bad("This branch has incomplete decision custody; inspect its history and do not reissue the question")
	}
	return &claim, nil
}

func requireUnaskedBranch(dir string, at int) error {
	claim, err := readBranchDecisionClaim(dir, at)
	if err != nil {
		return err
	}
	if claim != nil {
		return bad("This branch may already have issued its question. Check its history; do not ask again")
	}
	return nil
}

func allowBranchDecision(dir string, at int, binding *localDecisionBinding) error {
	claim, err := readBranchDecisionClaim(dir, at)
	if err != nil {
		return err
	}
	if claim != nil {
		if binding != nil && binding.want == claim.Mark {
			return nil
		}
		return bad("This branch already reserved this question. Check its history; only resume with an already-held reply")
	}
	plan, err := readBranchDecisionPlan(dir)
	if err != nil || plan == nil {
		return err
	}
	if plan.At != at || binding != nil && binding.branchPreparation != nil && *binding.branchPreparation == *plan {
		return nil
	}
	return bad("This cut is prepared for its branch decision; use the original --branch selection")
}
