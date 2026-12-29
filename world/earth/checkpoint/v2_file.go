package checkpoint

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/world/earth/model"
)

// WriteV2 stores an optional immutable V2 copy, separate from every legacy
// filename and format. Callers must provide source/parameter identity in source
// and retain the returned state digest in independently verified evidence.
// It does not create a trusted native resume endpoint by itself.
func WriteV2(dir string, day int, sourceSHA256 string, cells []model.V2CellState) (stateSHA256 string, err error) {
	if err = validateLocation(dir, day); err != nil {
		return "", err
	}
	source, err := parseDigest("source", sourceSHA256)
	if err != nil {
		return "", err
	}
	stateSHA256, err = HashV2(cells)
	if err != nil {
		return "", err
	}
	state, _ := parseDigest("state", stateSHA256)
	name := v2CheckpointPath(dir, day)
	if err = verifyV2File(name, day, source, state, len(cells), nil); err == nil {
		return stateSHA256, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("existing V2 checkpoint: %w", err)
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	temporary, err := os.CreateTemp(dir, ".earth-v2-checkpoint-*.tmp")
	if err != nil {
		return "", err
	}
	temporaryName := temporary.Name()
	defer func() {
		closeErr := temporary.Close()
		if closeErr != nil && !errors.Is(closeErr, fs.ErrClosed) {
			err = errors.Join(err, closeErr)
		}
		removeErr := os.Remove(temporaryName)
		if removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()
	var header [headerBytes]byte
	copy(header[:8], v2Magic)
	binary.LittleEndian.PutUint32(header[8:12], v2FormatVersion)
	binary.LittleEndian.PutUint64(header[12:20], uint64(day))
	binary.LittleEndian.PutUint64(header[20:28], uint64(len(cells)))
	copy(header[28:60], source[:])
	copy(header[60:92], state[:])
	buffer := bufio.NewWriterSize(temporary, 1<<20)
	if err = writeFull(buffer, header[:]); err != nil {
		return "", err
	}
	if err = writeV2Cells(buffer, cells); err != nil {
		return "", err
	}
	if err = buffer.Flush(); err != nil {
		return "", err
	}
	if err = temporary.Sync(); err != nil {
		return "", err
	}
	if err = temporary.Close(); err != nil {
		return "", err
	}
	if err = os.Link(temporaryName, name); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("publish V2 checkpoint without replacement: %w", err)
		}
		if err = verifyV2File(name, day, source, state, len(cells), nil); err != nil {
			return "", fmt.Errorf("concurrent V2 checkpoint: %w", err)
		}
	}
	return stateSHA256, nil
}

// ReadV2 checks every byte against caller-pinned day/source/state/count before
// returning state. These expectations must not be learned from the same file.
// Native authority, parameter/grid identity and both ledger-prefix proofs are
// separate host obligations; a matching checkpoint never grants them.
func ReadV2(dir string, day int, sourceSHA256, expectedStateSHA256 string, count int) ([]model.V2CellState, error) {
	if err := validateLocation(dir, day); err != nil {
		return nil, err
	}
	source, err := parseDigest("source", sourceSHA256)
	if err != nil {
		return nil, err
	}
	state, err := parseDigest("state", expectedStateSHA256)
	if err != nil {
		return nil, err
	}
	if _, err := v2FileSize(count); err != nil {
		return nil, err
	}
	var cells []model.V2CellState
	allocate := func() []model.V2CellState {
		cells = make([]model.V2CellState, count)
		return cells
	}
	if err := verifyV2File(v2CheckpointPath(dir, day), day, source, state, count, allocate); err != nil {
		return nil, err
	}
	return cells, nil
}

func v2CheckpointPath(dir string, day int) string {
	return filepath.Join(dir, fmt.Sprintf("v2-day-%09d.bin", day))
}

func verifyV2File(name string, day int, source, state [sha256.Size]byte, count int, allocate func() []model.V2CellState) (err error) {
	expectedSize, err := v2FileSize(count)
	if err != nil {
		return err
	}
	file, err := os.Open(name)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != expectedSize {
		return errors.New("V2 checkpoint is not a regular file of the expected size")
	}
	reader := bufio.NewReaderSize(file, 1<<20)
	var header [headerBytes]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return err
	}
	if string(header[:8]) != v2Magic || binary.LittleEndian.Uint32(header[8:12]) != v2FormatVersion {
		return errors.New("unsupported V2 checkpoint magic or version")
	}
	if binary.LittleEndian.Uint64(header[12:20]) != uint64(day) || binary.LittleEndian.Uint64(header[20:28]) != uint64(count) {
		return errors.New("V2 checkpoint day or count differs from externally pinned identity")
	}
	if !bytes.Equal(header[28:60], source[:]) || !bytes.Equal(header[60:92], state[:]) {
		return errors.New("V2 checkpoint source or state digest differs from external pin")
	}
	var cells []model.V2CellState
	if allocate != nil {
		cells = allocate()
	}
	digest := v2StateHasher(count)
	if err := readV2Cells(reader, digest, cells, count); err != nil {
		return err
	}
	if !bytes.Equal(digest.Sum(nil), state[:]) {
		return errors.New("V2 checkpoint body differs from externally pinned state digest")
	}
	var extra [1]byte
	if read, err := reader.Read(extra[:]); read != 0 || err != io.EOF {
		return errors.New("V2 checkpoint grew while being read")
	}
	return nil
}

func readV2Cells(reader io.Reader, digest hash.Hash, cells []model.V2CellState, count int) error {
	var encoded [v2CellBytes]byte
	for index := 0; index < count; index++ {
		if _, err := io.ReadFull(reader, encoded[:]); err != nil {
			return fmt.Errorf("V2 checkpoint cell %d: %w", index, err)
		}
		_, _ = digest.Write(encoded[:])
		if cells != nil {
			cells[index] = decodeV2Cell(encoded[:])
		}
	}
	return nil
}
