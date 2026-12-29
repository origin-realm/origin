package frameappend

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Writer is held by a single native run's writer. Its methods are not concurrent.
// The caller is responsible for keeping the file outside the native archive.
type Writer struct {
	file          *os.File
	headerBytes   int64
	frameBytes    int
	cellCount     int
	declared      uint8
	next          int
	lastPosition  uint64
	confirmedHead int
	ref           func(day int) (Ack, error)
	fault         error
}

// Open verifies every existing complete film frame against the native ACKs from
// a successful Opened/verification. ref must remain bound to that same immutable
// acknowledged prefix. A partial next frame is never treated as published.
// Opening a new file does not publish D0; the caller must supply its real state.
func Open(path string, header Header, confirmedHead int, ref func(day int) (Ack, error)) (*Writer, error) {
	if path == "" || !filepath.IsLocal(filepath.Base(path)) || !validDay(confirmedHead) || ref == nil {
		return nil, errors.New("film: output path and native acknowledged history are required")
	}
	if _, err := nativeRef(ref, 0); err != nil {
		return nil, err
	}
	headerData, declared, err := encodeHeader(header)
	if err != nil {
		return nil, err
	}
	file, err := openExclusive(path)
	if err != nil {
		return nil, fmt.Errorf("film: open output: %w", err)
	}
	w := &Writer{
		file: file, headerBytes: int64(len(headerData)), frameBytes: recordLength(len(header.Geometry)),
		cellCount: len(header.Geometry), declared: declared, confirmedHead: confirmedHead, ref: ref,
	}
	if err := w.openExisting(headerData); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return w, nil
}

func nativeRef(ref func(int) (Ack, error), day int) (Ack, error) {
	ack, err := ref(day)
	if err != nil {
		return Ack{}, fmt.Errorf("film: no verified native ACK for D%d: %w", day, err)
	}
	if !validAck(ack) || ack.Day != day {
		return Ack{}, fmt.Errorf("film: invalid native ACK for D%d", day)
	}
	return ack, nil
}

func (w *Writer) openExisting(header []byte) error {
	info, err := w.file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("film: output is not a regular file")
	}
	size := info.Size()
	headerPrefix := min(size, w.headerBytes)
	if err := requirePrefix(w.file, 0, header[:headerPrefix]); err != nil {
		return fmt.Errorf("film: file header does not match this world and projection: %w", err)
	}
	if size < w.headerBytes {
		if _, err := w.file.WriteAt(header[size:], size); err != nil {
			return fmt.Errorf("film: append header: %w", err)
		}
		return w.file.Sync()
	}
	frames := size - w.headerBytes
	complete := frames / int64(w.frameBytes)
	partial := frames%int64(w.frameBytes) != 0
	if complete > int64(w.confirmedHead)+1 || (partial && complete > int64(w.confirmedHead)) {
		return errors.New("film: file extends beyond the verified native head")
	}
	if complete == 0 {
		return nil
	}
	buffer := make([]byte, w.frameBytes)
	for day := 0; day < int(complete); day++ {
		if _, err := w.file.ReadAt(buffer, w.offset(day)); err != nil {
			return fmt.Errorf("film: read existing D%d: %w", day, err)
		}
		actual, err := decodeAck(buffer)
		if err != nil {
			return fmt.Errorf("film: invalid existing D%d: %w", day, err)
		}
		expected, err := nativeRef(w.ref, day)
		if err != nil {
			return err
		}
		if actual != expected || actual.Position <= w.lastPosition {
			return fmt.Errorf("film: existing D%d does not match the verified native ACK", day)
		}
		w.lastPosition = actual.Position
	}
	w.next = int(complete)
	return nil
}

func requirePrefix(file *os.File, offset int64, expected []byte) error {
	if len(expected) == 0 {
		return nil
	}
	actual := make([]byte, len(expected))
	if _, err := file.ReadAt(actual, offset); err != nil {
		return err
	}
	if !bytes.Equal(actual, expected) {
		return errors.New("stored bytes are not an exact prefix")
	}
	return nil
}

func (w *Writer) offset(day int) int64 {
	return w.headerBytes + int64(day)*int64(w.frameBytes)
}

// NextDay is the first unpublished day, never an inferred native head.
func (w *Writer) NextDay() int { return w.next }

// Append must be called with actual native material for this exact ACK, and never
// from a provisional Step/STARTED callback. For a day newer than the opened
// prefix its Ack must come directly from the writer's durable ACK callback.
// A duplicate exact frame returns false,nil. A torn tail is only completed if
// it matches this same verified day and material byte for byte. No gaps allowed.
func (w *Writer) Append(ack Ack, cells []Cell) (bool, error) {
	if w.file == nil {
		return false, errors.New("film: writer is closed")
	}
	if w.fault != nil {
		return false, fmt.Errorf("film: writer must be reopened after output failure: %w", w.fault)
	}
	if !validAck(ack) || len(cells) != w.cellCount {
		return false, errors.New("film: invalid ACK or frame grid size")
	}
	if ack.Day > w.next {
		return false, fmt.Errorf("film: D%d has no frame; cannot publish D%d", w.next, ack.Day)
	}
	if ack.Day <= w.confirmedHead {
		expected, err := nativeRef(w.ref, ack.Day)
		if err != nil {
			return false, err
		}
		if ack != expected {
			return false, fmt.Errorf("film: D%d is not the opened native ACK", ack.Day)
		}
	}
	data, err := encodeRecord(ack, cells, w.declared)
	if err != nil {
		return false, err
	}
	offset := w.offset(ack.Day)
	if ack.Day < w.next {
		return false, requirePrefix(w.file, offset, data)
	}
	if ack.Position <= w.lastPosition {
		return false, errors.New("film: native ACK position did not advance")
	}
	if err := w.appendAtEnd(offset, data); err != nil {
		w.fault = err
		return false, fmt.Errorf("film: D%d was not published: %w", ack.Day, err)
	}
	w.next++
	w.lastPosition = ack.Position
	return true, nil
}

func (w *Writer) appendAtEnd(offset int64, data []byte) error {
	info, err := w.file.Stat()
	if err != nil {
		return err
	}
	have := info.Size() - offset
	mark := int64(len(data) - 1)
	if have < 0 || have > mark {
		return errors.New("unexpected file length")
	}
	if err := requirePrefix(w.file, offset, data[:have]); err != nil {
		return fmt.Errorf("cannot recover torn tail: %w", err)
	}
	if have < mark {
		if _, err := w.file.WriteAt(data[have:mark], offset+have); err != nil {
			return err
		}
	}
	// Order the seal behind the durable payload even when resuming a suffix.
	if err := w.file.Sync(); err != nil {
		return err
	}
	if _, err := w.file.WriteAt(data[mark:], offset+mark); err != nil {
		return err
	}
	return w.file.Sync()
}

func (w *Writer) Close() error {
	if w.file == nil {
		return nil
	}
	file := w.file
	w.file = nil
	return file.Close()
}
