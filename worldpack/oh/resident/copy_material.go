package resident

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/worldpack/oh"
)

// CopyMaterial builds a private portable copy of a committed material-only
// ledger. dst and any explicitly mounted parent's parentDst are new roots
// under caller-owned staging. The resulting snapshot comes from independent
// replay of the staged bytes; publication and staging cleanup are separate.
func CopyMaterial(ctx context.Context, src *oh.Ledger, dst, parentDst string) (oh.Snapshot, error) {
	var empty oh.Snapshot
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if src == nil {
		return empty, errors.New("Specify the source ledger to copy its materials")
	}
	dst, err := cleanBundlePath(dst)
	if err != nil {
		return empty, err
	}
	if parentDst != "" {
		parentDst, err = cleanBundlePath(parentDst)
		if err != nil {
			return empty, err
		}
	}
	origin, err := bundleDirectoryAt(src.Directory())
	if err != nil {
		return empty, err
	}
	original, prepared, err := src.PrepareCopy()
	if err != nil {
		return empty, err
	}
	if err := checkPortableMaterialVolume(origin.path, original); err != nil {
		return empty, err
	}
	_, continued := original.Continuation()
	if continued != (parentDst != "") {
		return empty, errors.New("Explicitly select the bound parent ledger and a separate destination for it")
	}
	var parent bundleDirectory
	if continued {
		parent, err = bundleDirectoryAt(original.ParentDir())
		if err != nil {
			return empty, err
		}
	}
	target, err := prepared.WriteNew(dst, parentDst)
	if err != nil {
		return empty, fmt.Errorf("Could not copy the verified ledger pages: %w", err)
	}
	if err := copyChecked(ctx, origin.path, original, dst, parentDst); err != nil {
		return empty, fmt.Errorf("Could not copy the verified materials: %w", err)
	}
	copied, err := target.ReplayForCopy()
	if err != nil {
		return empty, fmt.Errorf("The copy could not be replayed independently: %w", err)
	}
	if err := checkPortableMaterialVolume(dst, copied); err != nil {
		return empty, fmt.Errorf("The copy is no longer a standalone material ledger: %w", err)
	}
	if !samePortableMaterialHead(original, copied) {
		return empty, errors.New("The copy does not match the source ledger's verification anchor, question rows, or tickets")
	}
	if err := checkPortableMaterial(ctx, dst, copied, &materialCapture{}, &materialCapture{}); err != nil {
		return empty, fmt.Errorf("The copy's materials or returned drafts could not be independently verified: %w", err)
	}
	if err := copyPageNotes(ctx, origin.path, dst, original, copied); err != nil {
		return empty, err
	}
	latest, err := src.ReplayForCopy()
	if err != nil {
		return empty, fmt.Errorf("Could not verify the source or bound parent ledger in the final check: %w", err)
	}
	if !samePortableMaterialHead(original, latest) || !origin.unchanged() || continued && !parent.unchanged() {
		return empty, errors.New("The source or bound parent ledger changed during copying")
	}
	if err := checkPortableMaterialVolume(origin.path, latest); err != nil {
		return empty, fmt.Errorf("The source was no longer a standalone material ledger at the final check: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	return copied, nil
}

func checkPortableMaterialVolume(dir string, s oh.Snapshot) error {
	if err := CheckMaterialVolume(dir, s); err != nil {
		return err
	}
	rows := s.Rows()
	if s.HistoricalRefusal() != "" || len(rows) == 0 || slices.ContainsFunc(rows, func(row oh.Row) bool {
		return !IsQuestion(row.Question)
	}) {
		return errors.New("Could not verify the source as a current, nonempty standalone material ledger")
	}
	return nil
}

func samePortableMaterialHead(a, b oh.Snapshot) bool {
	rows := a.Rows()
	if a.Digest != b.Digest || len(a.Log) != len(b.Log) || oh.Digest(rows) != oh.Digest(b.Rows()) {
		return false
	}
	left, leftBound := a.Continuation()
	right, rightBound := b.Continuation()
	if leftBound != rightBound || leftBound && oh.Digest(left) != oh.Digest(right) {
		return false
	}
	for _, row := range rows {
		if a.ReviewTicket(row.Task) != b.ReviewTicket(row.Task) {
			return false
		}
	}
	return true
}
