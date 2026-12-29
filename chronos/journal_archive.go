package chronos

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"path/filepath"
)

var (
	ErrJournalArchiveInput         = errors.New("journal archive: invalid input")
	ErrJournalArchiveLimit         = errors.New("journal archive: limit exceeded")
	ErrJournalArchiveFormat        = errors.New("journal archive: invalid framing or carrier")
	ErrJournalArchiveIdentity      = errors.New("journal archive: identity mismatch")
	ErrJournalArchiveSourceChanged = errors.New("journal archive: source changed")
)

const archiveChunk = 32768
const archiveFrame = 4194306

// JournalArchiveLimits has no unlimited values or implicit defaults.
type JournalArchiveLimits struct{ HistoryBytes, CarrierBytes int64 }

// JournalArchiveIdentity must be retained separately from the received carrier.
// It proves byte correspondence, not authenticity or replay authority.
type JournalArchiveIdentity struct {
	HistoryBytes  int64
	HistorySHA256 [32]byte
	CarrierBytes  int64
	CarrierSHA256 [32]byte
}

type archiveFile interface {
	io.Reader
	io.Writer
	Stat() (os.FileInfo, error)
	Sync() error
	Close() error
}
type archiveOpen func(string, int, os.FileMode) (archiveFile, error)

func archiveOSOpen(p string, f int, m os.FileMode) (archiveFile, error) { return os.OpenFile(p, f, m) }

// ArchiveJournal preserves a closed, caller-quiesced regular journal. A created
// destination is retained even on failure; retry with a new absent destination.
func ArchiveJournal(ctx context.Context, source, destination string, limits JournalArchiveLimits) (JournalArchiveIdentity, error) {
	return archiveJournal(ctx, source, destination, limits, nil, archiveOSOpen)
}

// MaterializeJournalArchive checks both externally pinned identities and the
// complete single-member carrier before success. It does not verify history.
func MaterializeJournalArchive(ctx context.Context, source, destination string, expected JournalArchiveIdentity, limits JournalArchiveLimits) error {
	_, err := archiveJournal(ctx, source, destination, limits, &expected, archiveOSOpen)
	return err
}

func archiveJournal(ctx context.Context, source, destination string, limits JournalArchiveLimits, expected *JournalArchiveIdentity, open archiveOpen) (identity JournalArchiveIdentity, err error) {
	phase := "validate"
	defer func() {
		if ctx != nil {
			err = errors.Join(err, ctx.Err())
		}
		if err != nil {
			identity = JournalArchiveIdentity{}
			err = fmt.Errorf("journal archive %s to %q: %w", phase, destination, err)
		}
	}()
	if ctx == nil || !filepath.IsAbs(source) || !filepath.IsAbs(destination) || limits.HistoryBytes <= 0 || limits.CarrierBytes <= 0 || limits.HistoryBytes > math.MaxInt64-1 || limits.CarrierBytes > math.MaxInt64-1 {
		return identity, ErrJournalArchiveInput
	}
	if expected != nil && (expected.HistoryBytes < 0 || expected.CarrierBytes <= 0 || expected.HistoryBytes > limits.HistoryBytes || expected.CarrierBytes > limits.CarrierBytes || expected.HistorySHA256 == [32]byte{} || expected.CarrierSHA256 == [32]byte{}) {
		return identity, ErrJournalArchiveInput
	}
	if err = ctx.Err(); err != nil {
		return identity, err
	}
	phase = "open source"
	before, err := os.Lstat(source)
	if err != nil {
		return identity, err
	}
	if !before.Mode().IsRegular() {
		return identity, ErrJournalArchiveInput
	}
	in, err := open(source, os.O_RDONLY, 0)
	if err != nil {
		return identity, err
	}
	defer func() { err = errors.Join(err, in.Close()) }()
	initial, err := in.Stat()
	if err != nil {
		return identity, err
	}
	if !archiveSame(before, initial) {
		return identity, ErrJournalArchiveSourceChanged
	}
	inputLimit := limits.HistoryBytes
	if expected != nil {
		inputLimit = expected.CarrierBytes
	}
	if initial.Size() > inputLimit {
		return identity, ErrJournalArchiveLimit
	}
	if expected != nil && initial.Size() != expected.CarrierBytes {
		return identity, ErrJournalArchiveIdentity
	}
	if err = ctx.Err(); err != nil {
		return identity, err
	}
	phase = "create destination"
	out, err := open(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return identity, err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	phase = "copy and validate"
	if expected == nil {
		identity, err = archiveEncode(ctx, in, out, initial.Size(), limits)
	} else {
		identity, err = archiveDecode(ctx, in, out, *expected)
	}
	after, statErr := in.Stat()
	pathAfter, pathErr := os.Lstat(source)
	err = errors.Join(err, statErr, pathErr)
	if statErr == nil && !archiveSame(initial, after) || pathErr != nil || !archiveSame(initial, pathAfter) {
		err = errors.Join(err, ErrJournalArchiveSourceChanged)
	}
	if err != nil {
		return identity, err
	}
	phase = "sync destination"
	if err = out.Sync(); err != nil {
		return identity, err
	}
	phase = "close and handoff"
	err = ctx.Err()
	return identity, err
}

func archiveSame(a, b os.FileInfo) bool {
	return b.Mode().IsRegular() && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

type archiveMeter struct {
	n int64
	h hash.Hash
}

func newArchiveMeter() *archiveMeter      { return &archiveMeter{h: sha256.New()} }
func (m *archiveMeter) add(p []byte)      { m.n += int64(len(p)); _, _ = m.h.Write(p) }
func (m *archiveMeter) sum() (v [32]byte) { copy(v[:], m.h.Sum(nil)); return }

type archiveWriter struct {
	ctx   context.Context
	w     io.Writer
	max   int64
	meter *archiveMeter
}

func (w *archiveWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > w.max-w.meter.n {
		return 0, ErrJournalArchiveLimit
	}
	n, err := w.w.Write(p)
	if n > 0 {
		w.meter.add(p[:n])
	}
	if n != len(p) && err == nil {
		err = io.ErrShortWrite
	}
	return n, err
}

type archiveReader struct {
	ctx   context.Context
	r     io.Reader
	meter *archiveMeter
}

func (r *archiveReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(p)
	if n > 0 {
		r.meter.add(p[:n])
	}
	return n, err
}

// archiveCopy bounds reads including one unwritten probe, and tracks physical
// frames without allocating a line. EOF must be observed, not inferred by count.
func archiveCopy(ctx context.Context, dst io.Writer, src io.Reader, max int64, meter *archiveMeter) error {
	var buf [archiveChunk]byte
	var frame int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		want := int64(len(buf))
		if left := max - meter.n + 1; left < want {
			want = left
		}
		n, err := src.Read(buf[:int(want)])
		if int64(n) > max-meter.n {
			return ErrJournalArchiveLimit
		}
		for _, b := range buf[:n] {
			frame++
			if frame > archiveFrame {
				return ErrJournalArchiveLimit
			}
			if b == '\n' {
				frame = 0
			}
		}
		if n > 0 {
			if e := ctx.Err(); e != nil {
				return e
			}
			written, e := dst.Write(buf[:n])
			if e != nil {
				return e
			}
			if written != n {
				return io.ErrShortWrite
			}
			meter.add(buf[:n])
		}
		if err != nil {
			if err != io.EOF {
				return err
			}
			if frame != 0 {
				return ErrJournalArchiveFormat
			}
			return nil
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
}

func archiveEncode(ctx context.Context, in io.Reader, out io.Writer, size int64, limits JournalArchiveLimits) (id JournalArchiveIdentity, err error) {
	raw, carrier := newArchiveMeter(), newArchiveMeter()
	zw := gzip.NewWriter(&archiveWriter{ctx, out, limits.CarrierBytes, carrier})
	input := newArchiveMeter()
	err = archiveCopy(ctx, zw, &archiveReader{ctx, io.LimitReader(in, size+1), input}, size, raw)
	// Early codec, framing or I/O refusal is not evidence of a changed source.
	// Only an observed growth probe or a clean but short input EOF is such proof.
	if input.n > size || err == nil && input.n != size {
		err = errors.Join(err, ErrJournalArchiveSourceChanged)
	}
	err = errors.Join(err, zw.Close())
	if err != nil {
		return id, err
	}
	return JournalArchiveIdentity{raw.n, raw.sum(), carrier.n, carrier.sum()}, nil
}

func archiveDecode(ctx context.Context, in io.Reader, out io.Writer, expected JournalArchiveIdentity) (id JournalArchiveIdentity, err error) {
	raw, carrier := newArchiveMeter(), newArchiveMeter()
	reader := bufio.NewReaderSize(&archiveReader{ctx, io.LimitReader(in, expected.CarrierBytes+1), carrier}, archiveChunk)
	header, err := reader.Peek(10)
	if err != nil {
		return id, errors.Join(ErrJournalArchiveFormat, err)
	}
	if !bytes.Equal(header, []byte{31, 139, 8, 0, 0, 0, 0, 0, 0, 255}) {
		return id, ErrJournalArchiveFormat
	}
	zr, err := gzip.NewReader(reader)
	if err != nil {
		return id, errors.Join(ErrJournalArchiveFormat, err)
	}
	zr.Multistream(false)
	err = archiveCopy(ctx, out, zr, expected.HistoryBytes, raw)
	err = errors.Join(err, zr.Close())
	var corrupt flate.CorruptInputError
	if errors.Is(err, gzip.ErrChecksum) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &corrupt) {
		err = errors.Join(ErrJournalArchiveFormat, err)
	}
	if err != nil {
		return id, err
	}
	if _, e := reader.ReadByte(); e != io.EOF {
		return id, errors.Join(ErrJournalArchiveFormat, e)
	}
	id = JournalArchiveIdentity{raw.n, raw.sum(), carrier.n, carrier.sum()}
	if id != expected {
		return JournalArchiveIdentity{}, ErrJournalArchiveIdentity
	}
	return id, nil
}
