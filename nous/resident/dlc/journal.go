package dlc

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
	"runtime"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/chronos"
)

const (
	journalVersion = "origin.resident.dlc/1"
	maxJournalLine = 256 << 10
)

type header struct {
	Version string `json:"version"`
}

type event struct {
	Generation bridge.Digest `json:"generation"`
	Stage      Stage         `json:"stage"`
	Artifacts  []Artifact    `json:"artifacts,omitempty"`
}

// CreateRegistry creates a new empty registry in an existing trusted directory.
// It refuses to replace any existing file.
func CreateRegistry(path string) (*Registry, error) {
	return openRegistry(path, true)
}

// OpenRegistry reconstructs an existing registry. It refuses a missing log or
// incomplete record rather than creating or repairing it.
func OpenRegistry(path string) (*Registry, error) {
	return openRegistry(path, false)
}

func openRegistry(path string, create bool) (_ *Registry, err error) {
	if path == "" {
		return nil, fmt.Errorf("%w: registry path is empty", bridge.ErrInvalidWire)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	flags := os.O_RDWR | os.O_APPEND
	info, statErr := os.Lstat(path)
	if create {
		if statErr == nil {
			return nil, &os.PathError{Op: "create registry", Path: path, Err: os.ErrExist}
		}
		if !errors.Is(statErr, os.ErrNotExist) {
			return nil, statErr
		}
		flags |= os.O_CREATE | os.O_EXCL
	} else {
		if statErr != nil {
			return nil, statErr
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("dlc: registry must be a regular file")
		}
	}

	owner, err := chronos.NewPersistentLedger(path + ".owner")
	if err != nil {
		return nil, err
	}
	r := &Registry{owner: owner, entries: make(map[bridge.Digest]Entry)}
	defer func() {
		if err != nil {
			if r.file == nil {
				err = errors.Join(err, owner.Release())
			} else {
				err = errors.Join(err, r.Close())
			}
		}
	}()
	r.file, err = os.OpenFile(path, flags, 0600)
	if err != nil {
		return nil, err
	}
	if create {
		line, err := encodeLine(header{Version: journalVersion})
		if err != nil {
			return nil, err
		}
		if err := writeAndSync(r.file, line); err != nil {
			return nil, err
		}
		if err := syncRegistryDirectory(filepath.Dir(path)); err != nil {
			return nil, err
		}
	} else if err := r.replay(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Registry) replay() error {
	reader := bufio.NewReaderSize(r.file, maxJournalLine)
	var h header
	line, err := reader.ReadSlice('\n')
	if err != nil || !decodeLine(line, &h) || h.Version != journalVersion {
		return fmt.Errorf("%w: invalid registry header", bridge.ErrUnknownOutcome)
	}
	for lineNumber := 2; ; lineNumber++ {
		line, err := reader.ReadSlice('\n')
		if err == io.EOF && len(line) == 0 {
			break
		}
		var record event
		if err != nil || !decodeLine(line, &record) {
			return fmt.Errorf("%w: invalid or unclosed registry record at line %d",
				bridge.ErrUnknownOutcome, lineNumber)
		}
		entry, err := r.nextEntry(record)
		if err != nil {
			return fmt.Errorf("%w: registry line %d: %w", bridge.ErrUnknownOutcome, lineNumber, err)
		}
		r.entries[entry.Generation] = entry
	}
	// A complete record may have survived an earlier uncertain Sync.
	// Establish a fresh storage boundary before making it observable.
	if err := r.file.Sync(); err != nil {
		return errors.Join(bridge.ErrUnknownOutcome, err)
	}
	return nil
}

func (r *Registry) commit(ctx context.Context, record event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ready(ctx); err != nil {
		return err
	}
	entry, err := r.nextEntry(record)
	if err != nil {
		return err
	}
	line, err := encodeLine(record)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.tainted = true
	if err := writeAndSync(r.file, line); err != nil {
		return err
	}
	r.entries[entry.Generation] = entry
	r.tainted = false
	return nil
}

func encodeLine(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(raw) >= maxJournalLine {
		return nil, fmt.Errorf("%w: registry line exceeds %d bytes", bridge.ErrInvalidWire, maxJournalLine)
	}
	return append(raw, '\n'), nil
}

func decodeLine(raw []byte, target any) bool {
	if json.Unmarshal(raw, target) != nil {
		return false
	}
	encoded, err := encodeLine(target)
	return err == nil && bytes.Equal(raw, encoded)
}

func writeAndSync(file *os.File, line []byte) error {
	n, err := file.Write(line)
	if err != nil {
		return errors.Join(bridge.ErrUnknownOutcome, err)
	}
	if n != len(line) {
		return errors.Join(bridge.ErrUnknownOutcome, io.ErrShortWrite)
	}
	if err := file.Sync(); err != nil {
		return errors.Join(bridge.ErrUnknownOutcome, err)
	}
	return nil
}

func syncRegistryDirectory(path string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	directory, err := os.Open(path)
	if err != nil {
		return errors.Join(bridge.ErrUnknownOutcome, err)
	}
	if err := errors.Join(directory.Sync(), directory.Close()); err != nil {
		return errors.Join(bridge.ErrUnknownOutcome, err)
	}
	return nil
}
