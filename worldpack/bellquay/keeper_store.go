package bellquay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/worldpack/bellquay/internal/keeperfile"
)

// All control files are exclusive, single-use evidence. An unsealed request
// is intentionally not reopenable as another opportunity to ask a chooser.
const (
	shiftWorld    = "world.jsonl"
	shiftStart    = "start.json"
	shiftAsk      = "question.json"
	shiftReply    = "answer.json"
	shiftTrace    = "submission.jsonl"
	shiftDecision = "decision.json"
	shiftCover    = "cover-request.json"
	shiftEnd      = "cover.json"
	pairAsk       = "second-question.json"
	pairReply     = "second-answer.json"
	pairDecision  = "second-decision.json"
	shiftMaxBytes = 1 << 20
)

// Two questions, at most one submission journal: the first attempt that
// spends the deadline closes both opportunities, regardless of its result.
type shiftSlot struct{ ask, reply, decision string }

var (
	firstSlot  = shiftSlot{shiftAsk, shiftReply, shiftDecision}
	secondSlot = shiftSlot{pairAsk, pairReply, pairDecision}
)

type shiftCut struct {
	Head    VisitHead `json:"head"`
	Journal spec.Hash `json:"journal_sha256"`
}

type shiftOpening struct {
	Version   string     `json:"v"`
	Run       spec.RunID `json:"run"`
	Scripture spec.Hash  `json:"scripture"`
	Keeper    string     `json:"keeper"`
	Cut       shiftCut   `json:"cut"`
}

type shiftQuestion struct {
	Start    spec.Hash       `json:"start_sha256"`
	Frame    KeeperFrame     `json:"frame"`
	Prepared resident.Record `json:"prepared"`
	Prior    spec.Hash       `json:"prior_decision_sha256,omitempty"`
}

func (slot shiftSlot) question(files shiftFiles, seat keeperSeat) shiftQuestion {
	q := shiftQuestion{Start: files.pin(shiftStart), Frame: seat.Frame, Prepared: seat.Record}
	if slot == secondSlot {
		q.Prior = files.pin(shiftDecision)
	}
	return q
}

type shiftAnswer struct {
	Question spec.Hash `json:"question_sha256"`
	Answer   string    `json:"answer"`
}

type shiftResult struct {
	Reply spec.Hash `json:"answer_sha256"`
	Trace spec.Hash `json:"submission_sha256,omitempty"`
	Cut   shiftCut  `json:"cut"`
}

type shiftFollow struct {
	Decision spec.Hash `json:"decision_sha256"`
	Keeper   string    `json:"operator_for"`
}

type shiftCovered struct {
	Follow spec.Hash `json:"cover_request_sha256"`
	Cut    shiftCut  `json:"cut"`
}

var errShiftChanged = keeperfile.ErrChanged

type shiftFile struct {
	data []byte
	info os.FileInfo
}
type shiftFiles map[string]shiftFile

func shiftRoot(dir string, fresh bool) (string, error) { return keeperfile.Root(dir, fresh) }

func readShiftFile(path string) (shiftFile, error) {
	data, info, err := keeperfile.Read(path, shiftMaxBytes)
	return shiftFile{data, info}, err
}

// The store is flat. Unknown names, links, partial traces and aliases do not
// become additional alternatives to the expected question or receipt.
func shiftSnapshot(ctx context.Context, root string) (shiftFiles, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := shiftRoot(root, false); err != nil {
		return nil, err
	}
	dir, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	// The largest complete save has two three-record decisions, a start,
	// a world and one submission. Always probe one name beyond that.
	names, listErr := dir.Readdirnames(10)
	if listErr != nil && !errors.Is(listErr, io.EOF) {
		return nil, errors.Join(listErr, dir.Close())
	}
	if err := dir.Close(); err != nil {
		return nil, err
	}
	if len(names) > 9 {
		return nil, errShiftChanged
	}
	files := make(shiftFiles, len(names))
	for _, name := range names {
		switch name {
		case shiftWorld, shiftStart, shiftAsk, shiftReply, shiftTrace, shiftDecision, shiftCover, shiftEnd,
			pairAsk, pairReply, pairDecision:
		default:
			return nil, errors.New("bellquay: unexpected keeper evidence")
		}
		file, err := readShiftFile(filepath.Join(root, name))
		if err != nil {
			return nil, err
		}
		files[name] = file
	}
	if len(files) != len(names) || files[shiftWorld].info == nil {
		return nil, errShiftChanged
	}
	return files, ctx.Err()
}

// Inspect a quiescent save without opening the original for write or repair.
func captureShift(ctx context.Context, root string) (shiftFiles, error) {
	world := filepath.Join(root, shiftWorld)
	if info, err := os.Lstat(world); err != nil || !info.Mode().IsRegular() || !keeperfile.Plain(info) {
		return nil, errShiftChanged
	}
	var files shiftFiles
	err := withShiftReadOwnership(world, func() error {
		var err error
		files, err = shiftSnapshot(ctx, root)
		return err
	})
	return files, err
}

func (files shiftFiles) same(next shiftFiles) bool {
	if len(files) != len(next) {
		return false
	}
	for name, before := range files {
		after, ok := next[name]
		if !ok || !os.SameFile(before.info, after.info) || !bytes.Equal(before.data, after.data) {
			return false
		}
	}
	return true
}

func (files shiftFiles) pin(name string) spec.Hash {
	return spec.DigestOf(files[name].data)
}

func shiftDecode(raw []byte, v any) error {
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("bellquay: malformed keeper record: %w", err)
	}
	canonical, err := json.Marshal(v)
	if err != nil || !bytes.Equal(canonical, raw) {
		return errors.New("bellquay: noncanonical keeper record")
	}
	return nil
}

func writeShift(ctx context.Context, root, name string, v any) (shiftFile, error) {
	if err := ctx.Err(); err != nil {
		return shiftFile{}, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return shiftFile{}, err
	}
	path := filepath.Join(root, name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return shiftFile{}, err
	}
	info, statErr := f.Stat()
	err = errors.Join(statErr, writeShiftBytes(f, raw), f.Close())
	if err != nil {
		return shiftFile{}, err
	}
	written, err := readShiftFile(path)
	if err != nil || !os.SameFile(info, written.info) || !bytes.Equal(raw, written.data) {
		return shiftFile{}, errShiftChanged
	}
	return written, nil
}

func writeShiftBytes(f *os.File, data []byte) error {
	n, err := f.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return f.Sync()
}
