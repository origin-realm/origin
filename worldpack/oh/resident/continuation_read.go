package resident

import (
	"context"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/worldpack/oh"
)

type archiveOpener func(string) (Archive, error)

func openBoundParent(s oh.Snapshot, open archiveOpener) (oh.Snapshot, Archive, error) {
	source, continued := s.Continuation()
	parent, mounted := s.Parent()
	if !continued || !mounted || parent.Digest != source.ParentDigest || len(parent.Log) != source.ParentSteps ||
		s.ParentDir() == "" {
		return oh.Snapshot{}, Archive{}, errors.New("The original parent ledger bound to this ledger is not mounted")
	}
	if err := rejectHost(s.ParentDir()); err != nil {
		return oh.Snapshot{}, Archive{}, err
	}
	if open == nil {
		open = Open
	}
	a, err := open(s.ParentDir())
	return parent, a, err
}

func inheritedRow(s oh.Snapshot, id string) (oh.Row, bool) {
	for _, row := range s.Prerequisites() {
		if row.Task == id {
			return row, true
		}
	}
	return oh.Row{}, false
}

func inheritedUse(row oh.Row) oh.Use {
	return oh.Use{Task: row.Task, Submission: row.Ticket, Tree: row.Submission.Tree, CheckInput: row.Submission.CheckInput}
}

func readInheritedProof(ctx context.Context, s oh.Snapshot, row oh.Row) (inheritedProof, error) {
	return readInheritedProofFrom(ctx, s, row, nil)
}

func readInheritedProofFrom(ctx context.Context, s oh.Snapshot, row oh.Row, open archiveOpener) (inheritedProof, error) {
	parent, a, err := openBoundParent(s, open)
	if err != nil {
		return inheritedProof{}, err
	}
	actual, ok := parent.RowAt(len(parent.Log), row.Task)
	if !ok || oh.Digest(actual) != oh.Digest(row) {
		return inheritedProof{}, errors.New("The read-only prerequisite does not match the verified original parent ledger")
	}
	return a.checkedParentProof(ctx, parent, actual)
}

// TakeInherited returns only the exact approved body for a prerequisite
// authorized by this continuation. It never exposes other parent versions.
func TakeInherited(ctx context.Context, s oh.Snapshot, id, kind string, ref oh.Ref) ([]byte, error) {
	if kind != "body" || ref == "" {
		return nil, errors.New("Retrieving a parent prerequisite requires its bound body fingerprint")
	}
	row, ok := inheritedRow(s, id)
	if !ok {
		return nil, errors.New("This is not a verified prerequisite selected for the continuation")
	}
	// The caller may have retained s before the disk parent was withdrawn.
	// Verify the mounted ledger once at this export boundary, not per proof.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parentDir := s.ParentDir()
	if err := rejectHost(parentDir); err != nil {
		return nil, err
	}
	matches, err := s.CheckMaterialContinuationParent()
	if err != nil {
		return nil, fmt.Errorf("Could not recheck the original parent ledger during retrieval: %w", err)
	}
	if !matches {
		return nil, errors.New("The original parent ledger no longer matches the continuation binding during retrieval")
	}
	proof, err := readInheritedProof(ctx, s, row)
	if err != nil {
		return nil, err
	}
	if ref != proof.detail.Submission.Body {
		return nil, errors.New("The specified fingerprint is not for the exact body of that verified prerequisite")
	}
	if err := checkContinuationMaterial(ctx, s); err != nil {
		return nil, err
	}
	return []byte(proof.detail.Body), nil
}

func checkContinuationMaterial(ctx context.Context, s oh.Snapshot) error {
	return checkContinuationMaterialFrom(ctx, s, nil)
}

func checkContinuationMaterialFrom(ctx context.Context, s oh.Snapshot, open archiveOpener) error {
	source, continued := s.Continuation()
	if !continued {
		return nil
	}
	parent, a, err := openBoundParent(s, open)
	if err != nil {
		return err
	}
	for _, id := range source.Selected {
		old, found := parent.RowAt(len(parent.Log), id)
		current, opened := s.RowAt(len(s.Log), id)
		if !found || !opened || oh.Digest(old.Question) != oh.Digest(current.Question) {
			return errors.New("A remaining question in the new ledger is not bound to the same original question in the parent ledger")
		}
		d, err := a.parentOriginal(ctx, parent, old)
		if err != nil {
			return fmt.Errorf("Remaining parent question %q: %w", id, err)
		}
		if continuationSpecialOriginal(d.Original) {
			return errors.New("Continuations do not activate corrections, reviews, or clarifications from the parent ledger")
		}
	}
	for _, row := range s.Prerequisites() {
		actual, found := parent.RowAt(len(parent.Log), row.Task)
		if !found || oh.Digest(actual) != oh.Digest(row) {
			return errors.New("The parent prerequisite does not match the continuation binding")
		}
		if _, err := a.checkedParentProof(ctx, parent, row); err != nil {
			return fmt.Errorf("Parent prerequisite %q: %w", row.Task, err)
		}
	}
	return nil
}
