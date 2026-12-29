package entry

import (
	"context"
	"path/filepath"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// LocalTaskFork is provided only by the local CLI and is not a public
// Request field. LawSource is the operator-selected source used to compile
// LawID, not bytes retrieved from the work volume or the history.
type LocalTaskFork struct {
	WorkRoot  string
	Question  string
	Ticket    string
	LawID     string
	LawSource []byte
}

// ForkResidentTask checks a work ticket, then uses the same native fork door
// as an ordinary CLI fork. It does not delegate law selection to the ticket.
func (e Engine) ForkResidentTask(ctx context.Context, r Request, local LocalTaskFork, send Emit) error {
	if e.LocalTaskRuleID == "" || r.World != e.LocalTaskRuleID {
		return bad("The fork receipt-inspection entry point is only for an explicitly selected task-v1 world")
	}
	if !filepath.IsAbs(local.WorkRoot) || local.Question == "" || !residenceRef(local.Ticket) {
		return bad("Specify the absolute path to the local work volume, original question number, and full review-record ref together")
	}
	return e.do(ctx, "fork", r, &local, nil, send)
}

func prepareResidentTaskFork(ctx context.Context, session *timeline.Session, parentDir string, w pack.World, r Request, local LocalTaskFork) (nativeRunInput, error) {
	if err := ctx.Err(); err != nil {
		return nativeRunInput{}, err
	}
	law, err := residentTaskForkLaw(r.Change)
	if err != nil {
		return nativeRunInput{}, err
	}
	if law != local.LawID {
		return nativeRunInput{}, bad("The law in the fork change does not match the successor law explicitly selected by the operator")
	}
	parent, err := localBookIdentity(parentDir)
	if err != nil {
		return nativeRunInput{}, err
	}
	book, prefix, err := session.VerifyPrefix(parentDir, *r.At)
	if err != nil {
		return nativeRunInput{}, err
	}
	offer, err := residentForkOffer(w, book.States[*r.At], r.History, *r.At, prefix)
	if err != nil {
		return nativeRunInput{}, err
	}
	source, err := readResidentForkSource(ctx, local.WorkRoot, local.Question, oh.Ref(local.Ticket), offer, local.LawSource)
	if err != nil {
		return nativeRunInput{}, err
	}
	change, err := encodeRecordedResidentFork(r.Change, source)
	if err != nil {
		return nativeRunInput{}, err
	}
	return nativeRunInput{expectedForkPrefix: prefix, forkChange: change, forkParent: parent}, nil
}
