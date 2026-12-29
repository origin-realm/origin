package resident

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident/countercheck"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

type MaterialQuestion struct {
	ID, Words, Contract, Native string
	Original                    []byte
	Needs                       []string
}

// ErrFileMaterialStale means the caller must re-open the intended volume
// before deciding whether to file the question again.
var ErrFileMaterialStale = errors.New("The material ledger changed or no longer matches; reopen it before confirming the filing")

// ErrMaterialIntakeUnverified means the volume did not pass the preflight;
// the intake has not stored the original or attempted to append.
var ErrMaterialIntakeUnverified = errors.New("The local material ledger did not pass its pre-filing check")

var errMaterialAlreadyFiled = errors.New("The material question ID already has a verified entry")

type materialIntakePolicy struct {
	returnExisting   bool
	requireCommitted bool
}

func (policy materialIntakePolicy) unverified(err error) error {
	if policy.returnExisting {
		return errors.Join(ErrMaterialIntakeUnverified, err)
	}
	return err
}

// FileMaterial files the person's exact words and original bytes. It does not
// release the volume, fill in an identity, or require a Git checkout.
func FileMaterial(ctx context.Context, dir, id, words string, original []byte) (oh.Snapshot, error) {
	return FileMaterialQuestion(ctx, dir, MaterialQuestion{ID: id, Words: words, Original: original})
}

// FileMaterialAt makes one intake attempt against the supplied snapshot of an
// already mounted ordinary material volume. It never files on a newer head.
func FileMaterialAt(ctx context.Context, dir, id, words string, original []byte, base oh.Snapshot) (oh.Snapshot, error) {
	return FileMaterialQuestionAt(ctx, dir, MaterialQuestion{ID: id, Words: words, Original: original}, base)
}

// FileMaterialQuestionAt also accepts ordinary material dependencies that
// have already passed in that same mounted snapshot.
func FileMaterialQuestionAt(ctx context.Context, dir string, q MaterialQuestion, base oh.Snapshot) (oh.Snapshot, error) {
	if q.Native != "" || q.Contract != "" {
		return base, errors.New("The follow-up filing entry point accepts only ordinary material questions")
	}
	return fileCheckedMaterialQuestion(ctx, oh.NewLedger(dir), q, nil, nil, &base, materialIntakePolicy{})
}

// FileMaterialOrExisting files a new ordinary question or returns the freshly
// verified snapshot of a registered ID without attempting an append. The
// caller decides whether its original bytes and words match that registration.
// If requireCommitted is true, a missing or unstarted ledger is refused.
func FileMaterialOrExisting(ctx context.Context, dir, id, words string, original []byte, requireCommitted bool) (oh.Snapshot, bool, error) {
	q := MaterialQuestion{ID: id, Words: words, Original: original}
	s, err := fileCheckedMaterialQuestion(ctx, oh.NewLedger(dir), q, nil, nil, nil, materialIntakePolicy{
		returnExisting: true, requireCommitted: requireCommitted,
	})
	if errors.Is(err, errMaterialAlreadyFiled) {
		return s, false, nil
	}
	if err != nil {
		return oh.Snapshot{}, false, err
	}
	return s, true, nil
}

// FileMaterialQuestion is the same intake path with optional dependencies and
// a validator contract for CLI operators.
func FileMaterialQuestion(ctx context.Context, dir string, q MaterialQuestion) (oh.Snapshot, error) {
	return FileCheckedMaterialQuestion(ctx, dir, q, nil)
}

// FileCheckedMaterialQuestion uses the caller's registered pure checkers.
// Without a registry, a native question cannot be filed or accepted on trust.
func FileCheckedMaterialQuestion(ctx context.Context, dir string, q MaterialQuestion, checks map[string]oh.MaterialCheck) (oh.Snapshot, error) {
	return fileCheckedMaterialQuestion(ctx, oh.NewLedger(dir), q, checks, nil, nil, materialIntakePolicy{})
}

// FileProblemQuestion validates the problem descriptor using the same parser
// supplied to the native checker. It does not create or verify an answer.
func FileProblemQuestion(ctx context.Context, dir string, q MaterialQuestion, checks map[string]oh.MaterialCheck,
	machine func([]byte) (string, error)) (oh.Snapshot, error) {
	if !IsProblemDescriptorChecker(q.Native) || machine == nil {
		return oh.Snapshot{}, errors.New("To file an original problem, specify the checker and problem reader for counter-problem/v1 or counter-segment/v1")
	}
	return fileCheckedMaterialQuestion(ctx, oh.NewLedger(dir), q, checks, machine, nil, materialIntakePolicy{})
}

func fileCheckedMaterialQuestion(ctx context.Context, ledger *oh.Ledger, q MaterialQuestion, checks map[string]oh.MaterialCheck,
	machine func([]byte) (string, error), base *oh.Snapshot, policy materialIntakePolicy) (oh.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return oh.Snapshot{}, err
	}
	if strings.TrimSpace(q.ID) == "" || strings.TrimSpace(q.ID) != q.ID || strings.TrimSpace(q.Words) == "" {
		return oh.Snapshot{}, errors.New("Provide a material question ID and nonempty exact wording; the ID must not have leading or trailing whitespace")
	}
	if err := validateMaterialOriginal(q.Original, q.Contract); err != nil {
		return oh.Snapshot{}, err
	}
	var native oh.MaterialCheck
	segment := countercheck.IsSegment(q.Native)
	if q.Native != "" {
		native = checks[q.Native]
		if native.Run == nil {
			return oh.Snapshot{}, fmt.Errorf("Unregistered native checker %q", q.Native)
		}
		if q.Contract != "" || !JSONObject(q.Original) {
			return oh.Snapshot{}, errors.New("Native verification requires a single JSON object as the original and does not accept the external --contract flag")
		}
		if IsProblemDescriptorChecker(q.Native) {
			if machine == nil {
				return oh.Snapshot{}, errors.New("File this version through the original-problem entry point")
			}
			if _, err := machine(q.Original); err != nil {
				return oh.Snapshot{}, fmt.Errorf("The problem original accepts only contract and machine, not a ready-made solution: %w", err)
			}
		}
		if native.Needs == "" && len(q.Needs) != 0 || native.Needs != "" && len(q.Needs) != 1 {
			return oh.Snapshot{}, errors.New("The number of prerequisites does not match the registered version of the native checker")
		}
		if segment && (!native.MatchOriginal || native.Needs != countercheck.SegmentNeeds(q.Native)) {
			return oh.Snapshot{}, errors.New("No fixed prerequisite for the same machine is registered for this segment checker")
		}
	}
	dir := ledger.Directory()
	if err := rejectHost(dir); err != nil {
		return oh.Snapshot{}, policy.unverified(err)
	}
	if len(checks) != 0 {
		ledger = ledger.WithMaterialChecks(checks)
	}
	// Amendments have already opened this ledger, but still need to verify
	// the current head and its materials before filing.
	s, err := materialIntakeBase(dir, ledger, base)
	if err != nil {
		return s, policy.unverified(err)
	}
	if policy.requireCommitted && s.Digest == "" {
		return s, ErrMaterialIntakeUnverified
	}
	if err := CheckMaterialVolume(dir, s); err != nil {
		return s, policy.unverified(err)
	}
	if _, err := Check(ctx, dir, s); err != nil {
		return s, policy.unverified(err)
	}
	rows := s.Rows()
	if policy.returnExisting {
		for _, row := range rows {
			if row.Task == q.ID {
				return s, errMaterialAlreadyFiled
			}
		}
	}
	if s.IntakeClosed() || len(rows) >= rules.TaskLimit {
		return s, errors.New("This ledger no longer accepts new material questions")
	}
	ids := make(map[string]oh.Row, len(rows))
	for _, row := range rows {
		if row.Task == q.ID {
			return s, errors.New("The question ID already exists; the original question and material will not be replaced")
		}
		ids[row.Task] = row
	}
	for _, need := range q.Needs {
		dependency, ok := ids[need]
		if !ok {
			return s, fmt.Errorf("Material prerequisite %q is missing or was specified more than once", need)
		}
		if q.Native != "" && dependency.Question.MaterialChecker != native.Needs {
			return s, fmt.Errorf("Native prerequisite %q did not use the required checker %q", need, native.Needs)
		}
		if native.MatchOriginal && dependency.Question.Material != oh.BytesDigest(q.Original) {
			return s, fmt.Errorf("The follow-up proof and prerequisite %q must use the same unmodified problem file", need)
		}
		if base != nil && dependency.Status != oh.Passed {
			return s, fmt.Errorf("File a follow-up question only after prerequisite %q has passed", need)
		}
		if segment && dependency.Status != oh.Passed {
			return s, fmt.Errorf("File a segment question only after prerequisite %q has a current passing native verification", need)
		}
		delete(ids, need)
	}
	if err := RejectHostedLedgerWrite(dir, &s); err != nil {
		return s, policy.unverified(err)
	}
	if err := CheckLedgerWriteDirectory(dir, s); err != nil {
		return s, policy.unverified(err)
	}
	archive, err := Create(dir)
	if err != nil {
		return s, err
	}
	ref, err := archive.Put(ctx, q.Original)
	if err != nil {
		return s, err
	}
	check := []string{CheckName, string(ref)}
	if q.Contract != "" {
		check = append(check, q.Contract)
	}
	updated, err := ledger.Append(s, oh.Entry{Task: q.ID, Question: &oh.Question{
		Words: q.Words, Kind: oh.Research, Material: ref, Check: check, Scope: []string{MaterialScope}, Needs: q.Needs,
		MaterialChecker: q.Native,
	}})
	if err != nil {
		if base != nil {
			if current, readErr := ledger.Open(); readErr == nil && !sameMaterialHead(s, current) {
				return updated, errors.Join(ErrFileMaterialStale, err)
			}
		}
		return updated, err
	}
	if record := updated.Log[len(updated.Log)-1]; record.Rejection != "" {
		return updated, fmt.Errorf("The material question at step %d was not accepted: %s", record.Step, record.Rejection)
	}
	return updated, nil
}

func materialIntakeBase(dir string, ledger *oh.Ledger, base *oh.Snapshot) (oh.Snapshot, error) {
	if base == nil {
		return ledger.Open()
	}
	// A no-entry Append checks the snapshot's originating directory without
	// opening a write session. Equal heads from different volumes are not enough.
	if _, err := ledger.Append(*base); err != nil {
		return oh.Snapshot{}, ErrFileMaterialStale
	}
	info, err := os.Stat(dir)
	if err != nil {
		return *base, fmt.Errorf("Could not open the mounted local material ledger: %w", err)
	}
	if !info.IsDir() {
		return *base, errors.New("A follow-up material question requires a mounted local ledger directory")
	}
	for _, row := range base.Rows() {
		if row.Question.MaterialChecker != "" {
			return *base, errors.New("Follow-up material questions can be filed only in an ordinary material ledger, not in a native verification ledger")
		}
	}
	current, err := ledger.Open()
	if err != nil {
		return *base, err
	}
	if !sameMaterialHead(*base, current) {
		return *base, ErrFileMaterialStale
	}
	return *base, nil
}

func sameMaterialHead(base, current oh.Snapshot) bool {
	return len(base.Log) == len(current.Log) && base.Digest == current.Digest
}

// CheckMaterialVolume enforces the standalone material intake boundary. It is
// read-only and accepts an empty, not-yet-released volume.
func CheckMaterialVolume(dir string, s oh.Snapshot) error {
	if err := rejectHost(dir); err != nil {
		return err
	}
	for _, row := range s.Rows() {
		if row.Question.Material == "" {
			return errors.New("This ledger already contains Git questions; use a separate local ledger for material questions")
		}
	}
	for _, record := range s.Log {
		if release := record.Entry.Release; record.Rejection == "" && release != nil && release.MaxUSDCents != 0 {
			return errors.New("This is not a zero-cost material ledger")
		}
	}
	return nil
}

func validateMaterialOriginal(original []byte, contract string) error {
	if !KnownContract(contract) {
		return fmt.Errorf("Unknown external verification contract %q", contract)
	}
	if len(original) > maxMaterial || !utf8.Valid(original) || strings.TrimSpace(string(original)) == "" {
		return errors.New("The original must be nonempty UTF-8 and at most 2 MiB")
	}
	if contract != "" && !JSONObject(original) {
		return errors.New("A material question with a checker contract requires one UTF-8 JSON original")
	}
	return nil
}

// CheckLedgerWriteDirectory restricts a first write to a fresh directory or
// the known recovery layout of an unstarted ledger. The caller must have
// opened s from dir successfully; Open and Append own cut/history validation.
func CheckLedgerWriteDirectory(dir string, s oh.Snapshot) error {
	if s.Digest != "" {
		return nil
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err == nil {
		dir = resolved
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	entries, err := readLocalLedgerDirectory(dir)
	if err != nil {
		return err
	}
	const refused = "An unstarted ledger needs a fresh directory or recognized recovery files"
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return err
		}
		name := entry.Name()
		switch {
		case ScopeRegularFile(info) && (name == "owner.lock" || name == "history.jsonl") && info.Size() == 0:
		case ScopeRegularFile(info) && (name == "cut.json" || ledgerStagingName(name, ".cut.json-")):
		case name == "materials" && info.IsDir():
			materials := filepath.Join(dir, name)
			if err := checkStagedLedgerMaterials(materials, "resident", ".entry-"); err != nil {
				return err
			}
		default:
			return errors.New(refused)
		}
	}
	return nil
}

func checkStagedLedgerMaterials(dir, subdir, stagingPrefix string) error {
	entries, err := readLocalLedgerDirectory(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return err
		}
		name := entry.Name()
		if subdir != "" && name == subdir && info.IsDir() {
			if err := checkStagedLedgerMaterials(filepath.Join(dir, subdir), "", ".artifact-"); err != nil {
				return err
			}
			continue
		}
		if !ScopeRegularFile(info) || !rules.ValidRef(oh.Ref(name)) && !ledgerStagingName(name, stagingPrefix) {
			return errors.New("The unstarted ledger contains unrecognized archive files")
		}
	}
	return nil
}

func ledgerStagingName(name, prefix string) bool {
	suffix, ok := strings.CutPrefix(name, prefix)
	_, err := strconv.ParseUint(suffix, 10, 64)
	return ok && err == nil
}

func rejectHost(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("Specify an explicit local material ledger directory")
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err == nil {
		root = resolved
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dirs := []string{root}
	if filepath.Base(root) == "acceptance" {
		dirs = append(dirs, filepath.Dir(root))
	}
	for _, path := range dirs {
		for _, marker := range []string{"host.lock", "residents.jsonl"} {
			_, err := os.Lstat(filepath.Join(path, marker))
			if err == nil {
				return errors.New("Manual material questions cannot be filed in an automated resident ledger")
			}
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// RejectHostedLedgerWrite is for actual writes. Pass an opened snapshot, or
// an empty snapshot before an exclusive new-directory creation. Pass nil only
// for recovery after Open fails, which may itself modify the ledger.
func RejectHostedLedgerWrite(dir string, snapshot *oh.Snapshot) error {
	if err := rejectHost(dir); err != nil {
		return err
	}
	if snapshot != nil && !slices.ContainsFunc(snapshot.Rows(), func(row oh.Row) bool {
		check := row.Question.Check
		return len(check) == 1 && (check[0] == "oh-evidence" || check[0] == "oh-counter")
	}) {
		return nil
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(root)
	if parent == root {
		return nil
	}
	legacy, err := hasEarlierHostMarkers(parent)
	if err != nil {
		return fmt.Errorf("Could not check for an earlier host layout: %w", err)
	}
	if legacy {
		return errors.New("This may be a hosted ledger from an earlier edition. Use its matching tools or choose a separate directory")
	}
	return nil
}

// The earlier host's smallest committed journal contains the three-field,
// 105-byte volume header, including its SHA-256 reference and final newline.
// A size match is only corroborating metadata; never open the journal here.
func hasEarlierHostMarkers(dir string) (bool, error) {
	const minimumJournalBytes = 105
	entries, err := readLocalLedgerDirectory(dir)
	if err != nil {
		return false, err
	}
	var lock, journal bool
	for _, entry := range entries {
		name := strings.ToLower(entry.Name())
		switch name {
		case "owner.lock", "host.lock", "history.jsonl", "residents.jsonl":
			continue
		}
		ext := filepath.Ext(name)
		if ext != ".lock" && ext != ".jsonl" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return false, err
		}
		if ScopeRegularFile(info) {
			lock = lock || ext == ".lock" && info.Size() == 0
			journal = journal || ext == ".jsonl" && info.Size() >= minimumJournalBytes
		}
	}
	return lock && journal, nil
}

func readLocalLedgerDirectory(dir string) ([]os.DirEntry, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("Specify an explicit local ledger directory")
	}
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	identity := ScopeFileInfo(path, true)
	if identity == nil {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, errors.New("The directory is not accessible as an ordinary local directory")
	}
	directory, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	current, err := directory.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(identity, current) {
		return nil, errors.New("The directory changed before its layout could be checked")
	}
	return directory.ReadDir(-1)
}
