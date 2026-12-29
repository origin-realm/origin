// Package checkpoint stores optional, immutable copies of acknowledged Earth
// state. A checkpoint never grants authority: its identity and digest must come
// from an independently verified native receipt.
package checkpoint

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	formatVersion = uint32(2)
	headerBytes   = 92
	cellBytes     = 19 * 8
	magic         = "ORGECUT\x00"
)

// Hash returns the SHA-256 of row-major state: exactly 19 signed int64 words
// per cell, little-endian, in the field order documented by encodeCell. Source,
// day, paths and timestamps are deliberately not part of the state digest.
// The caller must not mutate cells until this call returns.
func Hash(cells []model.CellState) (string, error) {
	if _, err := fileSize(len(cells)); err != nil {
		return "", err
	}
	digest := sha256.New()
	if err := writeCells(digest, cells); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// Write publishes day once, without replacing an existing file. Identical
// retries and concurrent identical writers succeed only after checking all
// existing bytes. Temporary files live beside the destination, and publication
// uses an atomic hard link; a filesystem without hard-link support is refused.
// The caller must not mutate cells until this call returns.
func Write(dir string, day int, sourceSHA256 string, cells []model.CellState) (stateSHA256 string, err error) {
	if err = validateLocation(dir, day); err != nil {
		return "", err
	}
	source, err := parseDigest("source", sourceSHA256)
	if err != nil {
		return "", err
	}
	stateSHA256, err = Hash(cells)
	if err != nil {
		return "", err
	}
	state, _ := parseDigest("state", stateSHA256)
	name := checkpointPath(dir, day)
	if err = verifyFile(name, day, source, state, len(cells), nil); err == nil {
		return stateSHA256, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("existing checkpoint: %w", err)
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	var header [headerBytes]byte
	copy(header[:8], magic)
	binary.LittleEndian.PutUint32(header[8:12], formatVersion)
	binary.LittleEndian.PutUint64(header[12:20], uint64(day))
	binary.LittleEndian.PutUint64(header[20:28], uint64(len(cells)))
	copy(header[28:60], source[:])
	copy(header[60:92], state[:])
	err = publishImmutable(name, ".earth-checkpoint-*.tmp", func(file *os.File) error {
		buffer := bufio.NewWriterSize(file, 1<<20)
		if err := writeFull(buffer, header[:]); err != nil {
			return err
		}
		if err := writeCells(buffer, cells); err != nil {
			return err
		}
		return buffer.Flush()
	}, func() error {
		return verifyFile(name, day, source, state, len(cells), nil)
	}, nil)
	if err != nil {
		return "", err
	}
	return stateSHA256, nil
}

// Neither Earth format replaces a cut. A concurrent publisher must have
// installed the identical bytes, as checked by the format's own reader.
func publishImmutable(name, tempPattern string, write func(*os.File) error, verify func() error, beforeLink func() error) (err error) {
	temporary, err := os.CreateTemp(filepath.Dir(name), tempPattern)
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer func() {
		if closeErr := temporary.Close(); closeErr != nil && !errors.Is(closeErr, fs.ErrClosed) {
			err = errors.Join(err, closeErr)
		}
		if removeErr := os.Remove(temporaryName); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()
	if err := write(temporary); err != nil {
		return err
	}
	if err := temporary.Sync(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if beforeLink != nil {
		if err := beforeLink(); err != nil {
			return err
		}
	}
	if err := os.Link(temporaryName, name); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("publish checkpoint without replacement: %w", err)
		}
		if err := verify(); err != nil {
			return fmt.Errorf("concurrent checkpoint: %w", err)
		}
	}
	return nil
}

// Read verifies the entire file against externally supplied identity before
// returning any state. Its allocation is exactly count cells; the header cannot
// request a larger allocation. Damaged optional copies may be discarded by the
// host and rebuilt from verified native history, never silently trusted.
func Read(dir string, day int, sourceSHA256, expectedStateSHA256 string, count int) ([]model.CellState, error) {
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
	if _, err := fileSize(count); err != nil {
		return nil, err
	}
	var cells []model.CellState
	allocate := func() []model.CellState {
		cells = make([]model.CellState, count)
		return cells
	}
	if err := verifyFile(checkpointPath(dir, day), day, source, state, count, allocate); err != nil {
		return nil, err
	}
	return cells, nil
}

func validateLocation(dir string, day int) error {
	if dir == "" || day < 0 {
		return errors.New("checkpoint requires a directory and nonnegative day")
	}
	return nil
}

func checkpointPath(dir string, day int) string {
	return filepath.Join(dir, fmt.Sprintf("day-%09d.bin", day))
}

func fileSize(count int) (int64, error) {
	if binary.Size(model.CellState{}) != cellBytes {
		return 0, errors.New("checkpoint state schema changed without a format version change")
	}
	if count < 0 || uint64(count) > uint64((math.MaxInt64-headerBytes)/cellBytes) {
		return 0, errors.New("checkpoint cell count exceeds file size range")
	}
	return headerBytes + int64(count)*cellBytes, nil
}

func parseDigest(label, text string) ([sha256.Size]byte, error) {
	var digest [sha256.Size]byte
	if len(text) != hex.EncodedLen(len(digest)) {
		return digest, fmt.Errorf("%s digest must contain 64 lowercase hex characters", label)
	}
	for _, character := range text {
		if !(character >= '0' && character <= '9' || character >= 'a' && character <= 'f') {
			return digest, fmt.Errorf("%s digest must contain 64 lowercase hex characters", label)
		}
	}
	_, err := hex.Decode(digest[:], []byte(text))
	return digest, err
}

// allocate is nil for streaming idempotence checks. It is called only after
// checking regular-file size and the entire externally pinned header.
func verifyFile(name string, day int, source, state [sha256.Size]byte, count int, allocate func() []model.CellState) (err error) {
	expectedSize, err := fileSize(count)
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
		return errors.New("checkpoint is not a regular file of the expected size")
	}
	reader := bufio.NewReaderSize(file, 1<<20)
	var header [headerBytes]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return err
	}
	if string(header[:8]) != magic || binary.LittleEndian.Uint32(header[8:12]) != formatVersion {
		return errors.New("unsupported checkpoint magic or version")
	}
	if binary.LittleEndian.Uint64(header[12:20]) != uint64(day) || binary.LittleEndian.Uint64(header[20:28]) != uint64(count) {
		return errors.New("checkpoint day or cell count differs from verified receipt")
	}
	if !bytes.Equal(header[28:60], source[:]) || !bytes.Equal(header[60:92], state[:]) {
		return errors.New("checkpoint source or state digest differs from verified receipt")
	}
	var cells []model.CellState
	if allocate != nil {
		cells = allocate()
	}
	digest := sha256.New()
	if err := readCells(reader, digest, cells, count); err != nil {
		return err
	}
	if !bytes.Equal(digest.Sum(nil), state[:]) {
		return errors.New("checkpoint body differs from verified state digest")
	}
	var extra [1]byte
	if read, err := reader.Read(extra[:]); read != 0 || err != io.EOF {
		return errors.New("checkpoint grew while being read")
	}
	return nil
}

func writeCells(writer io.Writer, cells []model.CellState) error {
	var encoded [cellBytes]byte
	for _, cell := range cells {
		encodeCell(encoded[:], cell)
		if err := writeFull(writer, encoded[:]); err != nil {
			return err
		}
	}
	return nil
}

func readCells(reader io.Reader, digest hash.Hash, cells []model.CellState, count int) error {
	var encoded [cellBytes]byte
	for index := 0; index < count; index++ {
		if _, err := io.ReadFull(reader, encoded[:]); err != nil {
			return fmt.Errorf("checkpoint cell %d: %w", index, err)
		}
		_, _ = digest.Write(encoded[:])
		if cells != nil {
			cells[index] = decodeCell(encoded[:])
		}
	}
	return nil
}

func writeFull(writer io.Writer, data []byte) error {
	written, err := writer.Write(data)
	if err == nil && written != len(data) {
		return io.ErrShortWrite
	}
	return err
}

// This field list is the version-2 state schema. Adding state requires a new
// format version, never dropping an unrecognized residual from a new state.
func encodeCell(encoded []byte, cell model.CellState) {
	words := [...]int64{
		cell.Heat.Air.Jm2, cell.Heat.Air.RemJ,
		cell.Heat.Land.Jm2, cell.Heat.Land.RemJ,
		cell.Heat.Ice.Jm2, cell.Heat.Ice.RemJ,
		cell.Heat.Sea.Jm2, cell.Heat.Sea.RemJ,
		cell.Water.VaporKg, cell.Water.SnowKg, cell.Water.NonLandSnowKg, cell.Water.LandLiquidKg,
		cell.Water.OceanLiquidKg, cell.Water.SeaIceKg,
		cell.Water.PrecipRem, cell.Water.SnowfallRem, cell.Water.EvapRem,
		cell.Flora.LiveKgC, cell.Flora.DetritusKgC,
	}
	for index, word := range words {
		binary.LittleEndian.PutUint64(encoded[index*8:(index+1)*8], uint64(word))
	}
}

func decodeCell(encoded []byte) model.CellState {
	var words [19]int64
	for index := range words {
		words[index] = int64(binary.LittleEndian.Uint64(encoded[index*8 : (index+1)*8]))
	}
	return model.CellState{
		Heat: model.HeatState{
			Air:  model.Energy{Jm2: words[0], RemJ: words[1]},
			Land: model.Energy{Jm2: words[2], RemJ: words[3]},
			Ice:  model.Energy{Jm2: words[4], RemJ: words[5]},
			Sea:  model.Energy{Jm2: words[6], RemJ: words[7]},
		},
		Water: model.WaterState{
			VaporKg: words[8], SnowKg: words[9], NonLandSnowKg: words[10], LandLiquidKg: words[11],
			OceanLiquidKg: words[12], SeaIceKg: words[13], PrecipRem: words[14],
			SnowfallRem: words[15], EvapRem: words[16],
		},
		Flora: model.FloraState{LiveKgC: words[17], DetritusKgC: words[18]},
	}
}
