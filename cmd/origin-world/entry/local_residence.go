package entry

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

const (
	maxIntakeMaterial = 2 << 20
	maxIntakeWords    = 16 << 10
	maxIntakeRequest  = 4*((maxIntakeMaterial+2)/3) + 6*maxIntakeWords + 128 + maxOriginJSON
)

// Unlike the public excerpt filter, this allows ordinary formulas and paths
// in explicitly requested local material, but not recognizable credentials.
var (
	intakeCredentialLiteral = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:api[-_ ]?key|(?:access|refresh)[-_ ]?token|client[-_ ]?secret|password|passwd|credential|authorization|token|secret|passphrase|secret[-_ ]?key|\p{Han}+)["']?[ \t]*[:=][ \t]*["']?[^\s"',;{}<>]`)
	intakeAuthCommand       = regexp.MustCompile(`(?m)^[ \t]*AUTH[ \t]+\S|(?i:\b[a-z0-9_.-]+(?:[-_](?:cli|ctl)|\.exe)[ \t]+auth[ \t]+\S|\bbearer[ \t]+[a-z0-9._~+/=-]{12,})`)
)

func containsIntakeCredential(text string) bool {
	return seatbudget.ContainsCredential(text, "") || intakeCredentialLiteral.MatchString(text) || intakeAuthCommand.MatchString(text)
}

type localResidence struct {
	residenceMount
	protected    []string
	mu           sync.Mutex
	moveIn       moveInState
	moveInOH     string
	moveInOHInfo os.FileInfo
	humanSeatDir string                  // optional isolated user-state root for tests
	humanRelease humanReleaseConsent     // guarded by mu
	keptMissing  workVolumeObservation   // guarded by mu
	workVolumes  []workVolumeObservation // guarded by mu
	keptRoot     string
	keptRootInfo os.FileInfo
}

// WithLocal explicitly designates one writable material volume. It does not
// create it or use any path sent by a browser. World histories, the portable
// state and existing read-only volumes must be outside the writable tree.
func (r Residences) WithLocal(dir string, protected ...string) (Residences, error) {
	if strings.TrimSpace(dir) == "" {
		return r, nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Residences{}, localConfigError()
	}
	local := &localResidence{residenceMount: residenceMount{
		ID: fmt.Sprintf("%x", sha256.Sum256([]byte("local\x00"+abs))), Label: "Local Residence", dir: abs,
	}, protected: append([]string(nil), protected...)}
	for _, mount := range r.mounts {
		local.protected = append(local.protected, mount.dir)
	}
	if err := local.checkPath(); err != nil {
		return Residences{}, err
	}
	r.local = local
	return r, nil
}

func localConfigError() problem {
	return problem{"local-residence-config", "Local residence must use a dedicated local directory, not a junction, and must not overlap another volume.", "Choose another directory; existing histories, residences, and portable state cannot be used as a write destination."}
}

func (l *localResidence) checkPath() error {
	if filepath.Dir(l.dir) == l.dir || strings.HasPrefix(filepath.VolumeName(l.dir), `\\`) {
		return localConfigError()
	}
	// Check every existing ancestor, including a dangling link. A missing
	// path alone is allowed; it is not created until the user files a piece.
	for dir := l.dir; ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) || err != nil && !errors.Is(err, os.ErrNotExist) {
			return localConfigError()
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	resolved, err := residenceTarget(l.dir)
	if rel, relErr := filepath.Rel(l.dir, resolved); err != nil || relErr != nil || rel != "." {
		return localConfigError()
	}
	for _, path := range l.protected {
		other, err := residenceTarget(path)
		if err != nil || withinResidence(l.dir, other) || withinResidence(other, l.dir) {
			return localConfigError()
		}
	}
	return nil
}

func residenceTarget(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	for dir := abs; ; dir = filepath.Dir(dir) {
		resolved, err := filepath.EvalSymlinks(dir)
		if err == nil {
			suffix, err := filepath.Rel(dir, abs)
			return filepath.Join(resolved, suffix), err
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(dir) == dir {
			return "", err
		}
	}
}

func withinResidence(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (l *localResidence) inspectLocalDirectory() (empty bool, err error) {
	if l.checkPath() != nil {
		return false, invalidResidence()
	}
	files, err := os.ReadDir(l.dir)
	if errors.Is(err, os.ErrNotExist) || err == nil && len(files) == 0 {
		if resident.CheckMaterialVolume(l.dir, oh.Snapshot{}) == nil {
			return true, nil
		}
		return false, invalidResidence()
	}
	if err != nil {
		return false, invalidResidence()
	}
	return false, nil
}

func (l *localResidence) openLocal(ctx context.Context) (oh.Snapshot, string, bool, error) {
	empty, err := l.inspectLocalDirectory()
	if empty || err != nil {
		return oh.Snapshot{}, "", empty, err
	}
	snapshot, boundary, err := l.residenceMount.open(ctx)
	if err != nil || resident.CheckMaterialVolume(l.dir, snapshot) != nil {
		return oh.Snapshot{}, "", false, invalidResidence()
	}
	return snapshot, boundary, false, nil
}

type intakeRequest struct {
	id       string
	words    string
	material []byte
	from     json.RawMessage
	quote    *intakeQuote
	// Non-nil only in the shared workroom, where no dependency must also match.
	needs []string
}

func decodeIntake(raw []byte) (intakeRequest, error) {
	return decodeIntakeFields(raw, residenceObject(raw))
}

func decodeIntakeFields(raw []byte, fields map[string]json.RawMessage) (intakeRequest, error) {
	var input intakeRequest
	input.from = fields["from"]
	if !utf8.Valid(raw) ||
		json.Unmarshal(fields["id"], &input.id) != nil || json.Unmarshal(fields["words"], &input.words) != nil ||
		!valid(input.id) || len(input.words) > maxIntakeWords || strings.TrimSpace(input.words) == "" {
		return input, badIntakeInput()
	}
	if rawQuote := fields["quoteRef"]; rawQuote != nil {
		quote, err := decodeIntakeQuote(fields, rawQuote, input.from)
		if err != nil {
			return input, err
		}
		input.quote = quote
	} else if strings.HasPrefix(input.id, quoteIDPrefix) || (len(fields) != 3 && (len(fields) != 4 || input.from == nil)) ||
		json.Unmarshal(fields["material"], &input.material) != nil || len(input.material) > maxIntakeMaterial || !utf8.Valid(input.material) ||
		strings.TrimSpace(string(input.material)) == "" {
		return input, badIntakeInput()
	}
	if containsIntakeCredential(input.words) || containsIntakeCredential(string(input.material)) {
		return input, problem{"intake-private", "The prompt or original may contain access credentials; nothing was written.", "Remove credentials before registering the material."}
	}
	return input, nil
}

var intakeConflict = problem{"intake-conflict", "This question ID is already bound to different prompt text, original material, or source.", "The existing question will not be replaced; please check again."}

func badIntakeInput() problem {
	return problem{"intake-input", "Provide a short English question ID, non-empty prompt text, and a UTF-8 original no larger than 2 MiB.", "Upload only the material you want recorded; the request cannot specify a directory or any other fields."}
}

func filedQuestion(record oh.Record) *oh.Question {
	q := record.Entry.Question
	if record.Rejection != "" || q == nil || q.Material == "" || !resident.OnlyMaterial(*q) ||
		len(q.Check) < 2 || oh.Ref(q.Check[1]) != q.Material {
		return nil
	}
	return q
}

func (l *localResidence) intake(ctx context.Context, input intakeRequest) (Row, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	empty, err := l.inspectLocalDirectory()
	if err != nil {
		return nil, false, err
	}
	if !empty && l.residenceMount.checkLedgerFiles() != nil {
		return nil, false, invalidResidence()
	}
	snapshot, created, err := resident.FileMaterialOrExisting(ctx, l.dir, input.id, input.words, input.material, !empty)
	if err == nil {
		if row, found, matchErr := l.intakeResult(snapshot, input); found {
			return row, created, matchErr
		}
		return nil, false, invalidResidence()
	}

	// The ordinary writer cannot replay a native checker question.
	// The established read path can still confirm an existing question.
	// A competing writer or an interrupted response can likewise leave
	// the exact question in the ledger; only read back, never append again.
	current, _, _, readErr := l.openLocal(ctx)
	if readErr == nil {
		if row, found, matchErr := l.intakeResult(current, input); found {
			return row, false, matchErr
		}
	} else if errors.Is(err, resident.ErrMaterialIntakeUnverified) {
		return nil, false, readErr
	}
	return nil, false, problem{"intake-not-filed", "There is no confirmation that the material was filed to the ledger.", "Refresh and check the local residence first. To retry, use the same question ID, prompt text, and exact same original."}
}

func (l *localResidence) intakeResult(snapshot oh.Snapshot, input intakeRequest) (Row, bool, error) {
	record, found, err := matchingIntakeRecord(snapshot, input)
	if err != nil || !found {
		return nil, found, err
	}
	return l.intakeReceipt(record), true, nil
}

func matchingIntakeRecord(snapshot oh.Snapshot, input intakeRequest) (oh.Record, bool, error) {
	for _, record := range snapshot.Log {
		if record.Entry.Task != input.id || record.Rejection != "" || record.Entry.Question == nil {
			continue
		}
		q := filedQuestion(record)
		if q == nil || q.Words != input.words || q.Material != oh.BytesDigest(input.material) ||
			input.needs != nil && !slices.Equal(q.Needs, input.needs) {
			return oh.Record{}, true, intakeConflict
		}
		return record, true, nil
	}
	return oh.Record{}, false, nil
}

func (l *localResidence) intakeReceipt(record oh.Record) Row {
	return Row{"v": 1, "ok": true, "type": "intake", "id": l.ID, "task": record.Entry.Task, "step": record.Step,
		"ref": record.Ref, "originalRef": record.Entry.Question.Material}
}

func (l *localResidence) original(ctx context.Context, ref, recordRef oh.Ref) (Row, error) {
	var volume workVolumeObservation
	if recordRef != "" {
		var release func()
		var err error
		volume, release, err = l.pinPageNoteVolume(l.ID)
		if err != nil {
			return nil, invalidResidence()
		}
		defer release()
	}
	snapshot, _, _, err := l.openLocal(ctx)
	if err != nil {
		return nil, err
	}
	row, err := l.originalAt(ctx, snapshot, ref, recordRef, false)
	if err != nil || recordRef == "" {
		return row, err
	}
	if !volume.current() {
		return nil, invalidResidence()
	}
	for _, record := range snapshot.Log {
		if record.Ref == recordRef {
			if anchor := ordinaryPageAnchor(snapshot, record); anchor != "" {
				row["pageAnchor"] = anchor
				row["pageTicket"] = l.observeWorkDirectory(volume.path, volume.info, true).ticket
			}
			break
		}
	}
	return row, nil
}

func (l *localResidence) originalAt(ctx context.Context, snapshot oh.Snapshot, ref, recordRef oh.Ref, shared bool) (Row, error) {
	for _, record := range snapshot.Log {
		if recordRef != "" && record.Ref != recordRef {
			continue
		}
		q := filedQuestion(record)
		if q == nil || q.Material != ref {
			continue
		}
		archive, err := resident.Open(l.dir)
		if err != nil {
			return nil, invalidResidence()
		}
		material, err := archive.Raw(ctx, ref)
		if err != nil {
			return nil, invalidResidence()
		}
		if shared && (submissionPath.Match(material) || recordRef != "" && submissionPath.MatchString(q.Words)) {
			return nil, problem{"intake-private", "The original or prompt may contain a local path; it will not be shown on the shared page.", "Check this material safely on this device."}
		}
		if containsIntakeCredential(string(material)) || recordRef != "" && containsIntakeCredential(q.Words) {
			return nil, problem{"intake-private", "The original or prompt may contain access credentials; it will not be shown on the page.", "Check this material safely on this device."}
		}
		row := Row{"v": 1, "ok": true, "type": "intake-material", "id": l.ID, "ref": ref, "material": material}
		if recordRef != "" {
			row["recordRef"] = record.Ref
			row["words"] = q.Words
		}
		return row, nil
	}
	if recordRef != "" {
		return nil, problem{"intake-material-missing", "The original does not match the selected question record.", "Select the corresponding question again from the local residence."}
	}
	return nil, problem{"intake-material-missing", "This original submitted to the local intake does not exist.", "Select a registered question from the local residence."}
}
