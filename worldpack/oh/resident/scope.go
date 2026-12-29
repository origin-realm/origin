package resident

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
)

const WorkScopeFile = "work-scope.txt"
const WorkScopePrefixPattern = "^sha256:[0-9a-f]{64}$"

var (
	workScopePrefix     = regexp.MustCompile(WorkScopePrefixPattern)
	errWorkScopeMissing = errors.New("No valid work-scope.txt was found alongside the local executable")
)

// WorkScope is a local selection, not permission to act on any book.
type WorkScope struct {
	programDir      string
	programIdentity scopePathIdentity
	file            string
	config          os.FileInfo
	raw             []byte
	books           []WorkScopeBook
	pins            map[string]int
}

type WorkScopeBook struct {
	Path           string
	Parent         string
	Prefix         string
	shared         bool
	identity       scopePathIdentity
	parentIdentity scopePathIdentity
}

// ReadWorkScope reads the configuration beside the given local executable.
func ReadWorkScope(program string) (*WorkScope, error) {
	scope, err := readWorkScopeConfig(program)
	if err != nil {
		return nil, err
	}
	scope.books, scope.pins, err = parseWorkScope(scope.raw)
	if err != nil {
		return nil, err
	}
	return scope, nil
}

func readWorkScopeConfig(program string) (*WorkScope, error) {
	scope, err := locateWorkScope(program)
	if err != nil {
		return nil, err
	}
	scope.raw, scope.config, err = readWorkScopeFile(scope.file)
	if err != nil {
		return nil, err
	}
	return scope, nil
}

func locateWorkScope(program string) (*WorkScope, error) {
	if !ScopeLocalPath(program) {
		return nil, errors.New("Could not locate the local executable that owns the work scope")
	}
	programDir, identity := workScopeDirectory(filepath.Dir(filepath.Clean(program)))
	if len(identity) == 0 {
		return nil, errors.New("Could not locate the directory of the local executable that owns the work scope")
	}
	file := filepath.Join(programDir, WorkScopeFile)
	return &WorkScope{programDir: programDir, programIdentity: identity, file: file}, nil
}

func (s *WorkScope) Books() []WorkScopeBook { return slices.Clone(s.books) }

// ConfigFingerprint binds a read handoff to this configuration's location
// and contents. It is not authorization or a filesystem object identifier.
func (s *WorkScope) ConfigFingerprint() oh.Ref {
	return oh.Digest(struct{ File, Text string }{s.file, string(s.raw)})
}

// SharedBook returns the selected path only for an explicit one-book share.
func (s *WorkScope) SharedBook() (string, error) {
	if len(s.books) != 1 || !s.books[0].shared {
		return "", errors.New("The full ledger is shown only when the work scope explicitly shares exactly one ledger; no ledger was selected")
	}
	return s.books[0].Path, nil
}

// CheckBook checks a fresh replay of the selected book against the scope's
// pins. It returns the first admitted material prefix reached before any
// refusal, so a caller comparing books can preserve the order of conflicts.
func (s *WorkScope) CheckBook(index int, snapshot oh.Snapshot) (string, error) {
	if index < 0 || index >= len(s.books) {
		return "", errors.New("The work scope does not specify that ledger; no ledger was selected")
	}
	if snapshot.HistoricalRefusal() != "" || snapshot.Sealed() || len(snapshot.Rows()) == 0 {
		return "", fmt.Errorf("Work scope line %d does not identify a verifiable current material ledger; no ledger was selected", index+1)
	}
	var firstMaterial string
	found := false
	for _, record := range snapshot.Log {
		prefix := snapshot.PrefixDigest(record.Step)
		if firstMaterial == "" && record.Rejection == "" && record.Entry.Question != nil && record.Entry.Question.Material != "" {
			firstMaterial = prefix
		}
		if owner, listed := s.pins[prefix]; listed {
			if owner != index {
				return firstMaterial, fmt.Errorf("Work scope line %d uses the same ledger prefix as another ledger; no ledger was selected", index+1)
			}
			found = true
		}
	}
	if !found {
		return firstMaterial, fmt.Errorf("Work scope line %d has a mismatched ledger prefix; no ledger was selected", index+1)
	}
	return firstMaterial, nil
}

// CheckSharedSnapshot adds the web write intake policy to the shared-book
// anchor check. Pass a fresh replay whose whole-book materials were checked.
func (s *WorkScope) CheckSharedSnapshot(snapshot oh.Snapshot) error {
	if _, err := s.SharedBook(); err != nil {
		return err
	}
	if _, err := s.CheckBook(0, snapshot); err != nil {
		return err
	}
	if _, continued := snapshot.Continuation(); continued || snapshot.IntakeClosed() {
		return errors.New("The shared material volume must be a standalone original ledger still open to claims")
	}
	if _, _, released := materialRelease(snapshot); !released {
		return errors.New("The shared material ledger has no actual zero-dollar release authorization")
	}
	return nil
}

// Unchanged checks the original directory identities, configuration file and
// bytes. It never parses or selects a replacement book.
func (s *WorkScope) Unchanged() error {
	for i, book := range s.books {
		if !book.Unchanged() {
			return fmt.Errorf("Work scope line %d changed during the check; reopen the handoff", i+1)
		}
	}
	return s.ConfigUnchanged()
}

// ConfigUnchanged checks just the configuration, for callers that already
// interleaved each book's identity check with a final ledger replay.
func (s *WorkScope) ConfigUnchanged() error {
	if !s.programIdentity.unchanged(s.programDir) {
		return errors.New("The work scope's directory changed; reopen the handoff")
	}
	live, info, err := readWorkScopeFile(s.file)
	if err != nil || !os.SameFile(s.config, info) || !bytes.Equal(s.raw, live) {
		return errors.New("The work scope changed during the check; reopen the handoff")
	}
	return nil
}

func (b WorkScopeBook) Unchanged() bool {
	return b.identity.unchanged(b.Path) && (b.Parent == "" || b.parentIdentity.unchanged(b.Parent))
}

func readWorkScopeFile(path string) ([]byte, os.FileInfo, error) {
	info := ScopeFileInfo(path, false)
	if info == nil {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return nil, nil, errWorkScopeMissing
		}
		return nil, nil, errors.New("No valid work-scope.txt was found alongside the local executable")
	}
	file, err := OpenScopeFile(path)
	if err != nil {
		return nil, nil, errors.New("Could not read the local work-scope.txt")
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !ScopeRegularFile(actual) || !os.SameFile(info, actual) {
		return nil, nil, errors.New("The local work-scope.txt changed")
	}
	raw, err := io.ReadAll(file)
	if err != nil || !utf8.Valid(raw) {
		return nil, nil, errors.New("work-scope.txt must be readable UTF-8 text")
	}
	return raw, info, nil
}

func workScopeLines(raw []byte) []string {
	return strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
}

func parseWorkScope(raw []byte) ([]WorkScopeBook, map[string]int, error) {
	// A one-original offer is not a working ledger, even for the same path.
	lines := slices.DeleteFunc(workScopeLines(raw), func(line string) bool {
		return strings.HasPrefix(line, keptWalkPrefix)
	})
	if len(lines) == 0 {
		return nil, nil, errors.New("The work scope does not specify a task ledger; no ledger was selected")
	}
	books := make([]WorkScopeBook, 0, len(lines))
	pins := make(map[string]int, len(lines))
	for i, line := range lines {
		part := strings.Split(strings.TrimSuffix(line, "\r"), "\t")
		pin, shared := strings.CutPrefix(part[0], "shared:")
		if (len(part) != 2 && len(part) != 3) || !workScopePrefix.MatchString(pin) {
			return nil, nil, fmt.Errorf("Work scope line %d must contain a ledger prefix, an absolute volume path, and optionally an absolute parent volume path, separated by tabs", i+1)
		}
		if shared && (len(lines) != 1 || len(part) != 2) {
			return nil, nil, errors.New("Sharing the full ledger requires one line with the ledger prefix and absolute volume path only; no parent is allowed")
		}
		if _, repeated := pins[pin]; repeated {
			return nil, nil, fmt.Errorf("Work scope line %d repeats a ledger prefix; no ledger was selected", i+1)
		}
		book := WorkScopeBook{Prefix: pin, shared: shared}
		book.Path, book.identity = workScopeDirectory(part[1])
		if len(part) == 3 {
			book.Parent, book.parentIdentity = workScopeDirectory(part[2])
		}
		info, parent := book.identity.leaf(), book.parentIdentity.leaf()
		if info == nil || len(part) == 3 && (parent == nil || os.SameFile(info, parent)) {
			return nil, nil, fmt.Errorf("Work scope line %d does not point to an existing local ledger or uses a junction; no ledger was selected", i+1)
		}
		for _, previous := range books {
			if os.SameFile(previous.identity.leaf(), info) {
				return nil, nil, fmt.Errorf("Work scope line %d points to the same ledger more than once; no ledger was selected", i+1)
			}
		}
		pins[pin] = i
		books = append(books, book)
	}
	return books, pins, nil
}

func ScopeLocalPath(path string) bool {
	return filepath.IsAbs(path) && !strings.HasPrefix(filepath.Clean(path), "\\\\") && !strings.ContainsAny(path, "\r\n\t\x00")
}

func ScopeDirectory(path string) (string, os.FileInfo) {
	clean, identity := workScopeDirectory(path)
	return clean, identity.leaf()
}

func ScopeFileInfo(path string, directory bool) os.FileInfo {
	return scopePathInfo(path, directory).leaf()
}

// Ordered from drive/filesystem root to the file or directory at the path.
type scopePathIdentity []os.FileInfo

func (identity scopePathIdentity) leaf() os.FileInfo {
	if len(identity) == 0 {
		return nil
	}
	return identity[len(identity)-1]
}

func (identity scopePathIdentity) unchanged(path string) bool {
	_, current := workScopeDirectory(path)
	return len(identity) != 0 && slices.EqualFunc(identity, current, os.SameFile)
}

func cleanWorkScopePath(path string) string {
	if !ScopeLocalPath(path) {
		return ""
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == "." || part == ".." {
			return ""
		}
	}
	return filepath.Clean(path)
}

func workScopeDirectory(path string) (string, scopePathIdentity) {
	path = cleanWorkScopePath(path)
	if path == "" {
		return "", nil
	}
	identity := scopePathInfo(path, true)
	// The empty-volume check still rejects host markers inside the directory
	// and in the parent of an acceptance directory, covering the CLI's host gate.
	if len(identity) == 0 || CheckMaterialVolume(path, oh.Snapshot{}) != nil {
		return "", nil
	}
	return path, identity
}
