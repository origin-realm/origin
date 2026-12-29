package house

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/nous/resident/dlc"
	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
)

const (
	maxObject   = 2 << 20
	volumeLimit = 40
	closeAt     = 280

	hostLockFile        = "host.lock"
	residentJournalFile = "residents.jsonl"
)

var errVolumeLayout = errors.New("unrecognized or incomplete resident volume; open old histories with their matching tools and use a separate, fresh directory for English edition work")

type event struct {
	Line     int           `json:"line"`
	Kind     string        `json:"event"`
	Task     string        `json:"task,omitempty"`
	Who      string        `json:"resident,omitempty"`
	Family   string        `json:"family,omitempty"`
	Model    string        `json:"model,omitempty"`
	Wake     int           `json:"wake,omitempty"`
	Ref      bridge.Digest `json:"digest,omitempty"`
	Entry    oh.Ref        `json:"acceptance_entry,omitempty"`
	Request  string        `json:"request,omitempty"`
	Reason   string        `json:"reason,omitempty"`
	Hold     int64         `json:"reserved_nano_usd,omitempty"`
	Paid     int64         `json:"charged_nano_usd,omitempty"`
	Picks    []string      `json:"picks,omitempty"`
	Deep     bool          `json:"long_turn,omitempty"`
	Replan   bool          `json:"replan,omitempty"`
	Handoff  bool          `json:"original_handoff,omitempty"`
	NextWait *waitChoice   `json:"next_wait,omitempty"`
	Return   *waitNotice   `json:"wait_receipt,omitempty"`
	Verdict  string        `json:"wait_verdict,omitempty"`
}

type journal struct {
	dir     string
	file    *os.File
	rows    []event
	testCut func(string)
}

// checkVolumeLayout distinguishes the English ledger from an uninitialized directory.
// A failed first open may leave scaffolding, but not an acceptance or budget ledger.
func checkVolumeLayout(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != residentJournalFile {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errVolumeLayout
		}
		if info.Size() == 0 {
			break
		}
		journal, err := os.Open(filepath.Join(dir, residentJournalFile))
		if err != nil {
			return err
		}
		defer journal.Close()
		first, err := bufio.NewReader(journal).ReadSlice('\n')
		var header event
		if err != nil || decode(first, &header) != nil ||
			header.Line != 1 || header.Kind != "volume" || header.Ref.Validate() != nil {
			return errVolumeLayout
		}
		return nil
	}
	var hasLock, hasEmptyJournal, hasScaffolding bool
	for _, entry := range entries {
		switch entry.Name() {
		case hostLockFile, residentJournalFile:
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if info.Mode().IsRegular() && info.Size() == 0 {
				if entry.Name() == hostLockFile {
					hasLock = true
				} else {
					hasEmptyJournal = true
				}
				continue
			}
		case "originals", "answers.git":
			if entry.IsDir() {
				hasScaffolding = true
				continue
			}
		default:
			if strings.HasPrefix(entry.Name(), ".answer-repo-") && entry.IsDir() {
				hasScaffolding = true
				continue
			}
		}
		return errVolumeLayout
	}
	if len(entries) != 0 && (!hasLock || hasScaffolding && !hasEmptyJournal) {
		return errVolumeLayout
	}
	return nil
}

func requireResidentJournal(dir string) error {
	if err := checkVolumeLayout(dir); err != nil {
		return err
	}
	_, err := os.Stat(filepath.Join(dir, residentJournalFile))
	return err
}

func readJournal(dir string, writing bool) (journal, error) {
	log := journal{dir: dir}
	if err := checkVolumeLayout(dir); err != nil {
		return log, err
	}
	name := filepath.Join(dir, residentJournalFile)
	raw, err := os.ReadFile(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return log, err
	}
	end := bytes.LastIndexByte(raw, '\n') + 1
	if end == 0 && len(raw) != 0 {
		return log, errors.New("incomplete resident volume header; cannot treat this as a fresh volume or set a new budget")
	}
	if end != 0 {
		for _, line := range bytes.Split(raw[:end-1], []byte{'\n'}) {
			var row event
			if err := decode(line, &row); err != nil || row.Line != len(log.rows)+1 || row.Kind == "" {
				return log, fmt.Errorf("resident ledger line %d is corrupt", len(log.rows)+1)
			}
			log.rows = append(log.rows, row)
		}
	}
	if !writing {
		return log, nil
	}
	// The host lock owns writes. Open with full write access on Windows so
	// a torn tail can be truncated before we seek to the append position.
	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return log, err
	}
	if end != len(raw) {
		if err := errors.Join(f.Truncate(int64(end)), f.Sync()); err != nil {
			return log, errors.Join(err, f.Close())
		}
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return log, errors.Join(err, f.Close())
	}
	log.file = f
	return log, nil
}

func (l *journal) add(row event) error {
	row.Line = len(l.rows) + 1
	data, err := json.Marshal(row)
	if err != nil {
		return err
	}
	if seatbudget.ContainsCredential(string(data), "") {
		return errors.New("resident ledger records must not contain credentials")
	}
	if _, err = l.file.Write(append(data, '\n')); err != nil {
		return err
	}
	if err = l.file.Sync(); err != nil {
		return err
	}
	l.rows = append(l.rows, row)
	l.checkpoint("resident-ledger")
	return nil
}

func (l *journal) checkpoint(point string) {
	if l.testCut != nil {
		l.testCut(point)
		return
	}
	crashPoint(point)
}

// crashPoint marks the places a power cut can fall between durable writes.
// Only tests replace it.
var crashPoint = func(string) {}

func (l journal) last(kind, task string) (event, bool) {
	for i := len(l.rows) - 1; i >= 0; i-- {
		e := l.rows[i]
		if e.Kind == kind && (task == "" || e.Task == task) {
			return e, true
		}
	}
	return event{}, false
}

type library struct{ objects *dlc.Archive }

func openLibrary(dir string, writing bool) (library, error) {
	dir = filepath.Join(dir, "originals")
	if writing {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return library{}, err
		}
	}
	objects, err := dlc.OpenArchive(dir, maxObject)
	return library{objects}, err
}

func (l library) put(ctx context.Context, value any) (bridge.Digest, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if seatbudget.ContainsCredential(string(raw), "") {
		return "", errors.New("the original may contain credentials; not saved")
	}
	ref := bridge.DigestBytes(raw)
	return ref, l.objects.Put(ctx, ref, bytes.NewReader(raw))
}

func (l library) get(ctx context.Context, ref bridge.Digest, dst any) error {
	f, err := l.objects.Open(ctx, ref)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	return decode(raw, dst)
}

func decode(raw []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("unexpected trailing content after JSON")
	}
	return nil
}
