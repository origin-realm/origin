package resident

import (
	"context"
	"errors"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

var errKeptPage = errors.New("Could not verify the selected local question page, so it was not kept as ordinary material. Reopen it in the original ledger")

// KeptMaterialPage is the exact ordinary page already selected in a local volume.
// Neither a task name nor a question reference alone identifies that selection.
type KeptMaterialPage struct {
	Task        string
	QuestionRef oh.Ref
	PageAnchor  oh.Ref
}

func checkedKeptPage(ctx context.Context, dir string, s oh.Snapshot, selected KeptMaterialPage) (pageNoteBinding, error) {
	page, step := bindPageNote(s, selected.Task)
	if step == 0 || selected.PageAnchor == "" || page.QuestionRef != selected.QuestionRef || selected.PageAnchor != s.SelectionAnchor(step) {
		return pageNoteBinding{}, errKeptPage
	}
	archive, err := Open(dir)
	if err != nil {
		return pageNoteBinding{}, errKeptPage
	}
	if _, err := archive.Raw(ctx, page.OriginalRef); err != nil {
		return pageNoteBinding{}, errKeptPage
	}
	return page, nil
}

func writableKeptPage(ctx context.Context, book bundleDirectory, s oh.Snapshot, selected KeptMaterialPage) (pageNoteBinding, error) {
	if !OrdinaryMaterialWork(s) || s.Sealed() {
		return pageNoteBinding{}, errKeptWrite
	}
	return checkedKeptPage(ctx, book.path, s, selected)
}

// FileKeptPageMaterial retains independent text at a checked page, without
// duplicating its original or adding anything to the journal or portable notes.
// It opens the selected volume before reading; the same physical observation
// remains bound even while an input file or pipe is being consumed.
func FileKeptPageMaterial(ctx context.Context, dir string, selected KeptMaterialPage, label string, read func() ([]byte, error)) (KeptMaterialSummary, error) {
	book, snapshot, anchor, err := keptVolume(ctx, dir)
	if err != nil {
		return KeptMaterialSummary{}, err
	}
	page, err := writableKeptPage(ctx, book, snapshot, selected)
	if err != nil {
		return KeptMaterialSummary{}, err
	}
	if !book.unchanged() {
		return KeptMaterialSummary{}, errKeptPlace
	}
	body, err := read()
	if err != nil {
		return KeptMaterialSummary{}, err
	}
	if !book.unchanged() {
		return KeptMaterialSummary{}, errKeptPlace
	}
	if err := ValidateKeptMaterial(label, body); err != nil {
		return KeptMaterialSummary{}, err
	}
	return keptPageMaterials(book, anchor, page).publish(ctx, label, body, func(current oh.Snapshot) error {
		binding, err := checkedKeptPage(ctx, book.path, current, selected)
		if err != nil || binding != page {
			return errKeptPage
		}
		return nil
	})
}

// ListKeptPageMaterials returns metadata only for the selected local page. A
// normal record or a record for another page is not damage to this page.
func ListKeptPageMaterials(ctx context.Context, dir string, selected KeptMaterialPage) (items []KeptMaterialSummary, incomplete bool, err error) {
	book, s, anchor, err := keptVolume(ctx, dir)
	if err != nil {
		return nil, false, err
	}
	page, err := checkedKeptPage(ctx, book.path, s, selected)
	if err != nil {
		return nil, false, err
	}
	return keptPageMaterials(book, anchor, page).list(ctx)
}

// ReadKeptPageMaterial returns text only against both the selected page and
// the record reference. It never searches another page or the ordinary list.
func ReadKeptPageMaterial(ctx context.Context, dir string, selected KeptMaterialPage, ref oh.Ref) (KeptMaterial, error) {
	if !rules.ValidRef(ref) {
		return KeptMaterial{}, errKeptRecord
	}
	book, s, anchor, err := keptVolume(ctx, dir)
	if err != nil {
		return KeptMaterial{}, err
	}
	page, err := checkedKeptPage(ctx, book.path, s, selected)
	if err != nil {
		return KeptMaterial{}, err
	}
	return keptPageMaterials(book, anchor, page).read(ctx, ref)
}
