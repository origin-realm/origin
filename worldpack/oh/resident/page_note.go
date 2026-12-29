package resident

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const (
	pageNotesDirectory = "page-notes-v1"
	maxPageNoteQuote   = 1024
	maxPageNoteBody    = 8 << 10
	maxPageNoteFile    = 64 << 10
)

// PageNote is a reader's own wording, not a submission, fact, or receipt of reading.
type PageNote struct {
	Quote string `json:"quote"`
	Body  string `json:"body"`
}

type pageNoteBinding struct {
	Task        string `json:"task"`
	QuestionRef oh.Ref `json:"questionRef"`
	OriginalRef oh.Ref `json:"originalSha256"`
	Prefix      string `json:"questionPrefix"`
}

type storedPageNote struct {
	Page pageNoteBinding `json:"page"`
	PageNote
}

func bindPageNote(s oh.Snapshot, task string) (pageNoteBinding, int) {
	q := questionRecord(s, task)
	if q.Entry.Question == nil || !IsQuestion(*q.Entry.Question) || q.Entry.Question.MaterialChecker != "" {
		return pageNoteBinding{}, 0
	}
	original := q.Entry.Question.Material
	prefix := s.PrefixDigest(q.Step)
	if original == "" || original != oh.Ref(q.Entry.Question.Check[1]) || prefix == "" {
		return pageNoteBinding{}, 0
	}
	return pageNoteBinding{task, q.Ref, original, prefix}, q.Step
}

// PageNoteAnchor locates a checked question page in this particular volume.
// Stored notes use the portable page binding instead, so they can be carried.
func PageNoteAnchor(s oh.Snapshot, task string) oh.Ref {
	_, step := bindPageNote(s, task)
	return s.SelectionAnchor(step)
}

func (p pageNoteBinding) folder() string {
	return filepath.Join(pageNotesDirectory, string(oh.Digest(p)))
}

func (n PageNote) validate(original string) error {
	if !validPageNoteText(n.Quote, maxPageNoteQuote) || !validPageNoteText(n.Body, maxPageNoteBody) {
		return errors.New("The quote and note must be nonempty UTF-8 and at most 1 KiB and 8 KiB, respectively")
	}
	if _, unique := ExactQuoteOffset(original, n.Quote); !unique {
		return errors.New("The quote must occur verbatim exactly once in the original on this page")
	}
	if seatbudget.ContainsCredential(n.Quote, "") || seatbudget.ContainsCredential(n.Body, "") {
		return errors.New("The quote or note may contain credentials; nothing was saved")
	}
	return nil
}

// ExactQuoteOffset locates the original bytes of a single occurrence. An
// absent quote has offset -1, and overlapping occurrences are not unique.
func ExactQuoteOffset(text, quote string) (offset int, unique bool) {
	first := strings.Index(text, quote)
	return first, quote != "" && first >= 0 && strings.LastIndex(text, quote) == first
}

func validPageNoteText(text string, limit int) bool {
	return len(text) <= limit && utf8.ValidString(text) && strings.TrimSpace(text) != ""
}

// FilePageNote adds a margin note only to the page selected by the caller.
// The anchor binds both the volume and the journal prefix through that question.
func FilePageNote(ctx context.Context, ledger *oh.Ledger, task string, question, anchor oh.Ref, note PageNote) (oh.Ref, error) {
	book, err := bundleDirectoryAt(ledger.Directory())
	if err != nil {
		return "", errors.New("Select an explicit standalone local material volume with no links to leave a page note")
	}
	s, err := ledger.Replay()
	if err != nil {
		return "", err
	}
	if err := CheckMaterialVolume(book.path, s); err != nil {
		return "", err
	}
	if _, continued := s.Continuation(); continued || s.HistoricalRefusal() != "" {
		return "", errors.New("Page notes are available only in a current standalone ordinary material volume")
	}
	page, step := bindPageNote(s, task)
	if anchor == "" || anchor != s.SelectionAnchor(step) || question != page.QuestionRef {
		return "", errors.New("The question ID, source-page locator, or material volume does not match the original page. No note was saved. Use resident handoff --id in the original volume to check")
	}
	archive, err := Open(book.path)
	if err != nil {
		return "", err
	}
	original, err := archive.Raw(ctx, page.OriginalRef)
	if err != nil {
		return "", errors.New("Could not verify the original before saving the page note")
	}
	if err := note.validate(string(original)); err != nil {
		return "", err
	}
	// A normal append does not change the page. A replacement must not be used
	// to publish from a stale binding even if it keeps the same task ID.
	current, err := ledger.Replay()
	if err != nil {
		return "", err
	}
	latest, step := bindPageNote(current, task)
	if latest != page || anchor != current.SelectionAnchor(step) || current.HistoricalRefusal() != "" {
		return "", errors.New("The original question page or volume changed before the note could be saved. Use resident handoff --id in the original volume to check")
	}
	return storePageNote(ctx, book, storedPageNote{Page: page, PageNote: note})
}

func storePageNote(ctx context.Context, book bundleDirectory, entry storedPageNote) (oh.Ref, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(entry)
	if err != nil || len(raw) > maxPageNoteFile {
		return "", errors.New("Could not save the complete page note")
	}
	if !book.unchanged() {
		return "", errors.New("The directory for page notes changed")
	}
	pagePath := filepath.Join(book.path, entry.Page.folder())
	for _, dir := range []string{filepath.Dir(pagePath), pagePath} {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("Could not create the page-note location: %w", err)
		}
		if err := timeline.CheckPortableDirectory(dir); err != nil {
			return "", errors.New("Page notes cannot be saved through links or outside this volume")
		}
	}
	page, err := bundleDirectoryAt(pagePath)
	if err != nil {
		return "", err
	}
	ref := oh.BytesDigest(raw)
	name := string(ref) + ".json"
	temp, err := os.CreateTemp(page.path, ".note-")
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	_, writeErr := temp.Write(raw)
	if err := errors.Join(writeErr, temp.Sync(), temp.Close()); err != nil {
		return "", err
	}
	if !book.unchanged() || !page.unchanged() {
		return "", errors.New("The page-note location changed")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.Link(temp.Name(), filepath.Join(page.path, name)); err != nil {
		if errors.Is(err, os.ErrExist) {
			if previous, err := readPageNoteBytes(page.path, name); err == nil && bytes.Equal(previous, raw) {
				return ref, nil
			}
		}
		return "", err
	}
	return ref, nil
}

func readPageNoteBytes(dir, name string) ([]byte, error) {
	f, err := timeline.OpenPortableFile(dir, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxPageNoteFile+1))
	if err != nil || len(raw) > maxPageNoteFile {
		return nil, errors.New("Could not read the complete page note")
	}
	return raw, timeline.RecheckPortableFile(f)
}

// ReadPageNotes returns only this page's checked notes. A broken attachment
// must not block normal access to the original question or its work history.
func (a Archive) ReadPageNotes(ctx context.Context, dir string, s oh.Snapshot, task string) ([]PageNote, bool) {
	entries, skipped := a.pageNoteEntries(ctx, dir, s, task)
	var notes []PageNote
	for _, entry := range entries {
		notes = append(notes, entry.PageNote)
	}
	return notes, skipped
}

func (a Archive) pageNoteEntries(ctx context.Context, dir string, s oh.Snapshot, task string) ([]storedPageNote, bool) {
	page, step := bindPageNote(s, task)
	if step == 0 {
		return nil, false
	}
	root := filepath.Join(dir, pageNotesDirectory)
	for _, folder := range []string{root, filepath.Join(dir, page.folder())} {
		if err := timeline.CheckPortableDirectory(folder); err != nil {
			return nil, !errors.Is(err, os.ErrNotExist)
		}
	}
	folder := filepath.Join(dir, page.folder())
	files, err := os.ReadDir(folder)
	if err != nil {
		return nil, true
	}
	original, err := a.Raw(ctx, page.OriginalRef)
	if err != nil {
		return nil, true
	}
	var entries []storedPageNote
	var skipped bool
	for _, file := range files {
		if strings.HasPrefix(file.Name(), ".note-") {
			continue // A concurrent write may be staging, not yet published.
		}
		raw, err := readPageNoteBytes(folder, file.Name())
		var entry storedPageNote
		if err != nil || string(oh.BytesDigest(raw))+".json" != file.Name() ||
			json.Unmarshal(raw, &entry) != nil || entry.Page != page || entry.validate(string(original)) != nil {
			skipped = true
			continue
		}
		canonical, err := json.Marshal(entry)
		if err != nil || !bytes.Equal(canonical, raw) {
			skipped = true
			continue
		}
		entries = append(entries, entry)
	}
	return entries, skipped
}

// PageNoteSource gives the exact original coordinates, never the note body.
type PageNoteSource struct {
	ID       string   `json:"id"`
	Question string   `json:"question"`
	Quotes   []string `json:"quotes"`
}

// ReadPageNoteSources finds verified notes across all of this book's rows.
// The boolean reports that damaged or detached entries were not shown.
func ReadPageNoteSources(ctx context.Context, dir string, s oh.Snapshot) ([]PageNoteSource, bool) {
	root := filepath.Join(dir, pageNotesDirectory)
	if err := timeline.CheckPortableDirectory(root); err != nil {
		return nil, !errors.Is(err, os.ErrNotExist)
	}
	folders, err := os.ReadDir(root)
	if err != nil {
		return nil, true
	}
	if len(folders) == 0 {
		return nil, false
	}
	unmatched := make(map[string]bool, len(folders))
	for _, folder := range folders {
		unmatched[folder.Name()] = true
	}
	archive, err := Open(dir)
	if err != nil {
		return nil, true
	}
	var sources []PageNoteSource
	var incomplete bool
	for _, row := range s.Rows() {
		if ctx.Err() != nil {
			return nil, true
		}
		page, step := bindPageNote(s, row.Task)
		if step == 0 {
			continue
		}
		name := filepath.Base(page.folder())
		if !unmatched[name] {
			continue
		}
		delete(unmatched, name)
		entries, skipped := archive.pageNoteEntries(ctx, dir, s, row.Task)
		incomplete = incomplete || skipped
		if len(entries) == 0 {
			continue
		}
		var quotes []string
		seen := make(map[string]bool, len(entries))
		for _, entry := range entries {
			if !seen[entry.Quote] {
				quotes = append(quotes, entry.Quote)
				seen[entry.Quote] = true
			}
		}
		sources = append(sources, PageNoteSource{row.Task, row.Question.Words, quotes})
	}
	return sources, incomplete || len(unmatched) != 0
}

func copyPageNotes(ctx context.Context, src, dst string, s, copied oh.Snapshot) error {
	if _, continued := s.Continuation(); continued {
		return nil
	}
	root := filepath.Join(src, pageNotesDirectory)
	if err := timeline.CheckPortableDirectory(root); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errors.New("Could not verify the page-note location; no copy was published")
	}
	folders, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	known := make(map[string]bool)
	a, err := Open(src)
	if err != nil {
		return err
	}
	target, err := bundleDirectoryAt(dst)
	if err != nil {
		return err
	}
	targetArchive, err := Open(dst)
	if err != nil {
		return err
	}
	for _, row := range s.Rows() {
		if page, step := bindPageNote(s, row.Task); step != 0 {
			known[filepath.Base(page.folder())] = true
		}
		entries, skipped := a.pageNoteEntries(ctx, src, s, row.Task)
		if skipped {
			return errors.New("Some page notes could not be verified; no copy was published")
		}
		for _, entry := range entries {
			if _, err := storePageNote(ctx, target, entry); err != nil {
				return fmt.Errorf("Could not carry the verified page notes: %w", err)
			}
		}
		readBack, corrupt := targetArchive.pageNoteEntries(ctx, dst, copied, row.Task)
		if corrupt || !slices.Equal(entries, readBack) {
			return errors.New("Could not read back and verify each page note in the copy; no copy was published")
		}
	}
	for _, folder := range folders {
		if !known[folder.Name()] {
			return errors.New("Some page-note locations do not correspond to the original questions in this volume; no copy was published")
		}
	}
	return ctx.Err()
}
