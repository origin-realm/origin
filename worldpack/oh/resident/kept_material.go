package resident

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const (
	keptMaterialsDirectory  = "kept-materials-v1"
	keptMaterialVersion     = "oh-kept-material/v1"
	keptPageMaterialVersion = "oh-kept-page-material/v1"
	keptPageMaterialPrefix  = "page-"
	MaxKeptMaterialBytes    = maxMaterial
	maxKeptMaterialLabel    = 96
	maxKeptMaterialRecord   = (MaxKeptMaterialBytes+2)/3*4 + 1024
)

var (
	errKeptVolume = errors.New("Keeping material requires an explicitly selected, initialized, standalone zero-cost local material volume; that volume could not be verified")
	errKeptPlace  = errors.New("The location for kept material could not be verified or has changed; the operation was not confirmed")
	errKeptWrite  = errors.New("New kept material is allowed only in an unsealed standalone ordinary material volume; verified material already kept in this volume remains readable")
	errKeptRecord = errors.New("Could not verify this kept original in the volume: its record is missing, corrupt, or does not match the fingerprint")
)

// KeptMaterialSummary contains only the author's optional label and the
// coordinates of a locally checked record; it is not a source verification.
type KeptMaterialSummary struct {
	Ref        oh.Ref `json:"ref"`
	Label      string `json:"label,omitempty"`
	BodySHA256 oh.Ref `json:"bodySha256"`
	Bytes      int    `json:"bytes"`
}

// KeptMaterial includes exact UTF-8 bytes only after an explicit read.
type KeptMaterial struct {
	KeptMaterialSummary
	Body []byte `json:"-"`
}

type keptMaterialRecord struct {
	Version string           `json:"version"`
	Anchor  oh.Ref           `json:"anchor"`
	Label   string           `json:"label"`
	Body    []byte           `json:"body"`
	Page    *pageNoteBinding `json:"page,omitempty"`
}

// keptMaterialScope is the local catalog for an already checked volume or
// exact page. A page scope can only be constructed with a binding by value.
type keptMaterialScope struct {
	book    bundleDirectory
	anchor  oh.Ref
	version string
	page    *pageNoteBinding
	prefix  string
	limit   int
}

func keptVolumeMaterials(book bundleDirectory, anchor oh.Ref) keptMaterialScope {
	return keptMaterialScope{book: book, anchor: anchor, version: keptMaterialVersion, limit: maxKeptMaterialRecord}
}

func keptPageMaterials(book bundleDirectory, anchor oh.Ref, page pageNoteBinding) keptMaterialScope {
	// The task ID is arbitrary journal text. Budget its exact JSON encoding.
	encoded, _ := json.Marshal(page)
	return keptMaterialScope{
		book: book, anchor: anchor, version: keptPageMaterialVersion, page: &page,
		prefix: keptPageMaterialPrefix + string(oh.BytesDigest(encoded)) + "-",
		limit:  maxKeptMaterialRecord + len(encoded) + len(`,"page":`) + len(keptPageMaterialVersion),
	}
}

func (s keptMaterialScope) filename(ref oh.Ref) string {
	return s.prefix + string(ref) + ".json"
}

func (s keptMaterialScope) pageMatches(page *pageNoteBinding) bool {
	if s.page == nil {
		return page == nil
	}
	return page != nil && *page == *s.page
}

func (r keptMaterialRecord) material(ref oh.Ref) KeptMaterial {
	summary := KeptMaterialSummary{Ref: ref, Label: r.Label, BodySHA256: oh.BytesDigest(r.Body), Bytes: len(r.Body)}
	return KeptMaterial{KeptMaterialSummary: summary, Body: r.Body}
}

// KeptMaterialAnchor verifies the native genesis and binds it to the actual
// local location, independently of questions, claims, or a seat release.
func KeptMaterialAnchor(ctx context.Context, dir string) (oh.Ref, error) {
	_, _, anchor, err := keptVolume(ctx, dir)
	return anchor, err
}

// InitializeKeptMaterialVolume creates a true zero-step local volume in a
// selected missing or empty directory. It admits no question or seat release.
func InitializeKeptMaterialVolume(ctx context.Context, dir string) (oh.Ref, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path, err := cleanBundlePath(dir)
	name := filepath.Base(path)
	// Strict native capture requires a portable name even at genesis.
	if err != nil || !filepath.IsLocal(name) || strings.HasPrefix(name, ".") ||
		strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") || strings.ContainsAny(name, ":\x00\r\n") {
		return "", errKeptVolume
	}
	parent, err := bundleDirectoryAt(filepath.Dir(path))
	if err != nil || CheckMaterialVolume(path, oh.Snapshot{}) != nil {
		return "", errKeptVolume
	}
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", errKeptVolume
	}
	book, err := bundleDirectoryAt(path)
	if err != nil {
		return "", errKeptVolume
	}
	files, err := os.ReadDir(book.path)
	if err != nil || len(files) != 0 || !parent.unchanged() || !book.unchanged() {
		return "", errors.New("Explicitly select a nonexistent or entirely empty local directory for the new volume; no volume was initialized")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := oh.NewLedger(book.path).InitializeLocalGenesis(); err != nil || !book.unchanged() {
		return "", errKeptVolume
	}
	return KeptMaterialAnchor(ctx, book.path)
}

// ValidateKeptMaterial checks the selected text and optional author's label.
// It never opens or initializes a volume.
func ValidateKeptMaterial(label string, body []byte) error {
	if len(label) > maxKeptMaterialLabel || !utf8.ValidString(label) || strings.ContainsFunc(label, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
	}) {
		return errors.New("The description is optional. If provided, it must be one UTF-8 line of at most 96 bytes with no control characters")
	}
	if len(body) == 0 || len(body) > MaxKeptMaterialBytes || !utf8.Valid(body) {
		return errors.New("A kept original must be nonempty UTF-8 and at most 2 MiB")
	}
	if seatbudget.ContainsCredential(label, "") || seatbudget.ContainsCredential(string(body), "") {
		return errors.New("The description or original may contain access credentials; nothing was confirmed as kept")
	}
	return nil
}

// Capture the kept directory's physical identity now. On Windows an Lstat
// result may defer obtaining the directory file ID until a later comparison.
func keptDirectoryAt(dir string) (bundleDirectory, error) {
	directory, err := bundleDirectoryAt(dir)
	if err != nil {
		return bundleDirectory{}, err
	}
	info := scopePathInfo(directory.path, true).leaf()
	if info == nil {
		return bundleDirectory{}, errKeptPlace
	}
	directory.info = info
	return directory, nil
}

func keptVolume(ctx context.Context, dir string) (bundleDirectory, oh.Snapshot, oh.Ref, error) {
	if err := ctx.Err(); err != nil {
		return bundleDirectory{}, oh.Snapshot{}, "", err
	}
	book, err := keptDirectoryAt(dir)
	if err != nil || CheckMaterialVolume(book.path, oh.Snapshot{}) != nil {
		return bundleDirectory{}, oh.Snapshot{}, "", errKeptVolume
	}
	// Later fixed native work may restrict new writing but does not revoke a
	// successfully retained original. Recheck the real journal, not a view
	// with the native entries removed or recognized by name alone.
	checks, err := FixedNativeMaterialChecks()
	if err != nil {
		return bundleDirectory{}, oh.Snapshot{}, "", errKeptVolume
	}
	s, genesis, err := oh.NewLedger(book.path).WithMaterialChecks(checks).ReplayLocalGenesis()
	if err != nil || s.HistoricalRefusal() != "" || CheckMaterialVolume(book.path, s) != nil || !book.unchanged() {
		return bundleDirectory{}, oh.Snapshot{}, "", errKeptVolume
	}
	if _, continued := s.Continuation(); continued {
		return bundleDirectory{}, oh.Snapshot{}, "", errKeptVolume
	}
	for _, row := range s.Rows() {
		if !IsQuestion(row.Question) {
			return bundleDirectory{}, oh.Snapshot{}, "", errKeptVolume
		}
	}
	// Link and alias checks already ran. Recover the real path spelling so
	// case-sensitive paths stay distinct even on Windows.
	location, err := filepath.EvalSymlinks(book.path)
	if err != nil || !book.unchanged() {
		return bundleDirectory{}, oh.Snapshot{}, "", errKeptVolume
	}
	anchor := oh.BytesDigest([]byte("oh-kept-material-anchor-v1\x00" + location + "\x00" + genesis))
	return book, s, anchor, ctx.Err()
}

func openKeptVolume(ctx context.Context, dir string, anchor oh.Ref) (bundleDirectory, oh.Snapshot, error) {
	if !rules.ValidRef(anchor) {
		return bundleDirectory{}, oh.Snapshot{}, errKeptVolume
	}
	book, s, actual, err := keptVolume(ctx, dir)
	if err == nil && actual != anchor {
		err = errKeptVolume
	}
	return book, s, err
}

// FileKeptMaterial publishes one immutable local object without writing the
// journal or ordinary materials. Repeating the same selection returns its ref.
func FileKeptMaterial(ctx context.Context, dir string, anchor oh.Ref, label string, body []byte) (KeptMaterialSummary, error) {
	if err := ValidateKeptMaterial(label, body); err != nil {
		return KeptMaterialSummary{}, err
	}
	book, s, err := openKeptVolume(ctx, dir, anchor)
	if err != nil {
		return KeptMaterialSummary{}, err
	}
	if !OrdinaryMaterialWork(s) || s.Sealed() {
		return KeptMaterialSummary{}, errKeptWrite
	}
	return keptVolumeMaterials(book, anchor).publish(ctx, label, body, nil)
}

func (s keptMaterialScope) record(label string, body []byte) ([]byte, oh.Ref, error) {
	entry := keptMaterialRecord{Version: s.version, Anchor: s.anchor, Label: label, Body: body, Page: s.page}
	raw, err := json.Marshal(entry)
	if err != nil || len(raw) > s.limit {
		return nil, "", errKeptRecord
	}
	return raw, oh.BytesDigest(raw), nil
}

func (s keptMaterialScope) publish(ctx context.Context, label string, body []byte, recheckPage func(oh.Snapshot) error) (KeptMaterialSummary, error) {
	raw, ref, err := s.record(label, body)
	if err != nil {
		return KeptMaterialSummary{}, err
	}
	if err := storeKeptMaterial(ctx, s.book, s.anchor, ref, s.filename(ref), raw, recheckPage); err != nil {
		return KeptMaterialSummary{}, err
	}
	return KeptMaterialSummary{Ref: ref, Label: label, BodySHA256: oh.BytesDigest(body), Bytes: len(body)}, nil
}

func storeKeptMaterial(ctx context.Context, book bundleDirectory, anchor, ref oh.Ref, name string, raw []byte, recheckPage func(oh.Snapshot) error) error {
	path := filepath.Join(book.path, keptMaterialsDirectory)
	if !book.unchanged() {
		return errKeptPlace
	}
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return errKeptPlace
	}
	folder, err := keptDirectoryAt(path)
	if err != nil {
		return errKeptPlace
	}
	// The staging file is not in the public list. A crash before publication
	// cannot make it a readable record.
	temp, err := os.CreateTemp(book.path, ".oh-kept-")
	if err != nil {
		return errKeptPlace
	}
	defer func() {
		if book.unchanged() {
			_ = os.Remove(temp.Name())
		}
	}()
	_, writeErr := temp.Write(raw)
	if err := errors.Join(writeErr, temp.Sync(), temp.Close()); err != nil {
		return errKeptPlace
	}
	current, s, err := openKeptVolume(ctx, book.path, anchor)
	if err != nil {
		return err
	}
	if !OrdinaryMaterialWork(s) || s.Sealed() {
		return errKeptWrite
	}
	if !os.SameFile(book.info, current.info) || !folder.unchanged() {
		return errKeptPlace
	}
	if recheckPage != nil {
		if err := recheckPage(s); err != nil {
			return err
		}
		if !book.unchanged() || !folder.unchanged() {
			return errKeptPlace
		}
	}
	if err := publishKeptRecord(temp.Name(), filepath.Join(folder.path, name)); err != nil {
		if previous, readErr := readKeptBytes(folder, name, ref, len(raw)); readErr != nil || !bytes.Equal(previous, raw) {
			return errKeptRecord
		}
	}
	if !book.unchanged() || !folder.unchanged() {
		return errKeptPlace
	}
	return nil
}

// ListKeptMaterials returns checked coordinates, never the original text.
// A corrupt or foreign entry is omitted and reports an incomplete list.
func ListKeptMaterials(ctx context.Context, dir string, anchor oh.Ref) (items []KeptMaterialSummary, incomplete bool, err error) {
	book, _, err := openKeptVolume(ctx, dir, anchor)
	if err != nil {
		return nil, false, err
	}
	return keptVolumeMaterials(book, anchor).list(ctx)
}

func (s keptMaterialScope) list(ctx context.Context) (items []KeptMaterialSummary, incomplete bool, err error) {
	folder, err := keptDirectoryAt(filepath.Join(s.book.path, keptMaterialsDirectory))
	if errors.Is(err, os.ErrNotExist) && s.book.unchanged() {
		return s.emptyList(0), false, nil
	}
	if err != nil {
		return nil, false, errKeptPlace
	}
	files, err := os.ReadDir(folder.path)
	if err != nil {
		return nil, false, errKeptPlace
	}
	items = s.emptyList(len(files))
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		name := file.Name()
		if s.page == nil && strings.HasPrefix(name, keptPageMaterialPrefix) {
			continue
		}
		value, matches := strings.CutPrefix(name, s.prefix)
		if !matches {
			continue
		}
		digest, named := strings.CutSuffix(value, ".json")
		ref := oh.Ref(digest)
		if !named || !rules.ValidRef(ref) {
			incomplete = true
			continue
		}
		entry, err := s.readRecord(folder, ref)
		if err != nil {
			incomplete = true
			continue
		}
		items = append(items, entry.KeptMaterialSummary)
	}
	if !s.unchanged(folder) {
		return nil, false, errKeptPlace
	}
	return items, incomplete, ctx.Err()
}

func (s keptMaterialScope) emptyList(capacity int) []KeptMaterialSummary {
	if s.page != nil {
		return nil
	}
	return make([]KeptMaterialSummary, 0, capacity)
}

// ReadKeptMaterial verifies the explicit ref and volume binding before
// returning that record's original bytes. It records no event of reading.
func ReadKeptMaterial(ctx context.Context, dir string, anchor, ref oh.Ref) (KeptMaterial, error) {
	if !rules.ValidRef(ref) {
		return KeptMaterial{}, errKeptRecord
	}
	book, _, err := openKeptVolume(ctx, dir, anchor)
	if err != nil {
		return KeptMaterial{}, err
	}
	return keptVolumeMaterials(book, anchor).read(ctx, ref)
}

func (s keptMaterialScope) read(ctx context.Context, ref oh.Ref) (KeptMaterial, error) {
	folder, err := keptDirectoryAt(filepath.Join(s.book.path, keptMaterialsDirectory))
	if err != nil {
		return KeptMaterial{}, errKeptRecord
	}
	entry, err := s.readRecord(folder, ref)
	if err != nil {
		return KeptMaterial{}, err
	}
	if !s.unchanged(folder) {
		return KeptMaterial{}, errKeptPlace
	}
	if err := ctx.Err(); err != nil {
		return KeptMaterial{}, err
	}
	return entry, nil
}

func (s keptMaterialScope) unchanged(folder bundleDirectory) bool {
	if s.page != nil {
		return folder.unchanged() && s.book.unchanged()
	}
	return s.book.unchanged() && folder.unchanged()
}

func (s keptMaterialScope) readRecord(folder bundleDirectory, ref oh.Ref) (KeptMaterial, error) {
	raw, err := readKeptBytes(folder, s.filename(ref), ref, s.limit)
	if err != nil {
		return KeptMaterial{}, err
	}
	var entry keptMaterialRecord
	if json.Unmarshal(raw, &entry) != nil || entry.Version != s.version || entry.Anchor != s.anchor ||
		!s.pageMatches(entry.Page) || ValidateKeptMaterial(entry.Label, entry.Body) != nil {
		return KeptMaterial{}, errKeptRecord
	}
	canonical, err := json.Marshal(entry)
	if err != nil || !bytes.Equal(canonical, raw) {
		return KeptMaterial{}, errKeptRecord
	}
	return entry.material(ref), nil
}

func readKeptBytes(folder bundleDirectory, name string, ref oh.Ref, limit int) ([]byte, error) {
	f, err := timeline.OpenPortableFile(folder.path, name)
	if err != nil {
		return nil, errKeptRecord
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || len(raw) > limit || oh.BytesDigest(raw) != ref || timeline.RecheckPortableFile(f) != nil {
		return nil, errKeptRecord
	}
	return raw, nil
}
