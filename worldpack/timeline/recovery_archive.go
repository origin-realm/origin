package timeline

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
)

const recoveryArchivePrefix = "recovery-tail-"

type recoveryArchive struct {
	Version      int    `json:"version"`
	Reason       string `json:"reason"`
	Position     int    `json:"position"`
	Offset       int64  `json:"offset"`
	PrefixRoot   string `json:"prefix_root"`
	OriginalRoot string `json:"original_root"`
	Cut          []byte `json:"original_cut"`
	Tail         []byte `json:"tail"`
}

// Rule-aware recovery has already checked the retained history. Bound the
// pending publication and retain the exact marker while the writer is held.
func archivePendingTail(dir string, c cut, prefix []byte) error {
	tail, err := readRecoveryTail(dir, c)
	if err != nil {
		return err
	}
	var current cut
	marker, err := readCutBytes(dir, &current)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, c) {
		return errors.New("published cut changed before the pending tail could be archived")
	}
	return archiveAndTruncate(dir, c, marker, prefix, tail)
}

func archiveAndTruncate(dir string, c cut, marker, prefix, tail []byte) error {
	if len(tail) == 0 {
		return nil
	}
	name, err := saveRecoveryArchive(dir, c, marker, prefix, tail)
	if err != nil {
		return fmt.Errorf("saving recovery archive before truncation: %w", err)
	}
	if err := truncateJournal(filepath.Join(dir, journalName), c.Bytes); err != nil {
		return fmt.Errorf("truncating pending publication (saved in %s): %w", name, err)
	}
	return nil
}

func saveRecoveryArchive(dir string, c cut, marker, prefix, tail []byte) (string, error) {
	archive := recoveryArchive{
		Version:      1,
		Reason:       "uncommitted publication",
		Position:     c.Position,
		Offset:       c.Bytes,
		PrefixRoot:   c.Root,
		OriginalRoot: recoveryOriginalRoot(prefix, tail),
		Cut:          marker,
		Tail:         tail,
	}
	data, err := json.Marshal(archive)
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	name := recoveryArchiveName(data)
	path := filepath.Join(dir, name)
	switch err := regularFile(path); {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return name, err
	default:
		previous, err := os.ReadFile(path)
		if err != nil {
			return name, err
		}
		if !bytes.Equal(previous, data) {
			return name, errors.New("existing recovery archive has different bytes")
		}
	}
	// Use the same file sync and durable rename as cut publication. Repeat
	// them on retry: the name may exist after a failed directory sync.
	return name, publishFile(dir, name, data)
}

func recoveryOriginalRoot(prefix, tail []byte) string {
	h := sha256.New()
	_, _ = h.Write(prefix)
	_, _ = h.Write(tail)
	return fmt.Sprintf("sha256:%x", h.Sum(nil))
}

func recoveryArchiveName(data []byte) string {
	return fmt.Sprintf("%s%x.json", recoveryArchivePrefix, sha256.Sum256(data))
}

// RestoreInterrupted puts back the exact journal and marker saved by
// interrupted recovery. The archive must be named as published in dir; a moved
// or advanced journal is never overwritten unless its contents still match
// this recovery boundary. The archive is kept on success and on failure.
func RestoreInterrupted(dir, name string) error {
	if filepath.Base(name) != name || !strings.HasPrefix(name, recoveryArchivePrefix) {
		return errors.New("timeline: supply the recovery archive filename inside the timeline")
	}
	return withWriter(dir, func() error {
		return restoreRecoveryArchive(dir, name)
	})
}

func restoreRecoveryArchive(dir, name string) error {
	path := filepath.Join(dir, name)
	if err := regularFile(path); err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if recoveryArchiveName(data) != name {
		return errors.New("timeline: recovery archive fingerprint differs")
	}
	var archive recoveryArchive
	if err := json.Unmarshal(data, &archive); err != nil {
		return err
	}
	var original cut
	if err := json.Unmarshal(archive.Cut, &original); err != nil {
		return err
	}
	if archive.Version != 1 || !original.Pending || len(archive.Tail) == 0 ||
		original.Position != archive.Position || original.Bytes != archive.Offset || original.Root != archive.PrefixRoot {
		return errors.New("timeline: invalid recovery archive boundary")
	}

	var current cut
	currentMarker, err := readCutBytes(dir, &current)
	if err != nil {
		return err
	}
	clean := original
	clean.Pending = false
	cleanMarker, err := encodeCut(clean)
	if err != nil {
		return err
	}
	if !bytes.Equal(currentMarker, archive.Cut) && !bytes.Equal(currentMarker, cleanMarker) {
		return errors.New("timeline: current cut is not the recovery boundary")
	}
	// Run may have removed the empty journal before creating a fresh genesis.
	// capture accepts a missing file only at the empty genesis boundary.
	prefix, hasTail, _, err := capture(dir, original, true)
	if err != nil {
		return err
	}
	if recoveryOriginalRoot(prefix, archive.Tail) != archive.OriginalRoot {
		return errors.New("timeline: journal does not match the archived recovery boundary")
	}
	if hasTail {
		tail, err := readRecoveryTail(dir, original)
		if err != nil {
			return err
		}
		if !bytes.Equal(tail, archive.Tail) {
			return errors.New("timeline: current journal has a different tail")
		}
	}
	// Publish the complete journal first. An interruption between the two
	// publications leaves the archived bytes in place and can be retried.
	if err := publishFile(dir, journalName, append(prefix, archive.Tail...)); err != nil {
		return err
	}
	return publishFile(dir, cutName, archive.Cut)
}
