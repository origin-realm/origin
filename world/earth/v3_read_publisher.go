package earth

import (
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/v3"
)

type V3AReadPublication struct {
	Day         int
	Anchor      chronos.PrefixAnchor
	StateSHA256 string
	IndexPath   string
	IndexSHA256 string
	Err         error // an observer error, not a native ACK failure
}

type v3AExportFrame struct {
	Day         int                  `json:"day"`
	StateSHA256 string               `json:"state_sha256"`
	Anchor      chronos.PrefixAnchor `json:"anchor"`
	File        string               `json:"file"`
	SHA256      string               `json:"sha256"`
}

type v3AExportIndex struct {
	Schema             string               `json:"schema"`
	VerificationCommit string               `json:"verification_commit"`
	VerificationMode   string               `json:"verification"`
	Scope              string               `json:"scope"`
	AionID             string               `json:"aion_id"`
	WorldHash          spec.Hash            `json:"world_hash"`
	RunID              spec.RunID           `json:"run_id"`
	InputSHA256        string               `json:"input_sha256"`
	PhysicsSHA256      string               `json:"physics_parameters_sha256"`
	HeadDay            int                  `json:"head_day"`
	HeadAnchor         chronos.PrefixAnchor `json:"head_anchor"`
	Frames             []v3AExportFrame     `json:"frames"`
}

// v3AReadPublisher augments an already authorized Pace call; it cannot start
// a writer. The caller defers detach. Both returned hooks are composed with
// any existing sealed-observation hooks, after their native commit boundary.
func (s *v3Clock) v3AReadPublisher(from, until int, dir, revision string, report func(V3AReadPublication)) (native.PaceHooks, func(), error) {
	if from < 0 || until <= from || dir == "" || len(revision) != 40 {
		return native.PaceHooks{}, nil, errors.New("earth V3-A read publisher: explicit ordered interval, directory and revision required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return native.PaceHooks{}, nil, err
	}
	index := v3AExportIndex{Schema: "soliii.globe." + s.readFamily + ".read-set/1", VerificationCommit: revision, VerificationMode: "native-live-acks", Scope: "complete globe display with wet and air transfers; not a native runoff checkpoint",
		InputSHA256: s.parameters.Material.InputSHA256, PhysicsSHA256: s.parameterSHA}
	wanted := func(day int) bool {
		if day <= from || day > until {
			return false
		}
		if s.readFamily == "v3-b" && (day == 1 || day == 32) {
			return true // controlled early column comparisons, same acknowledged writer
		}
		date := calendarFor(day)
		return day == until || date.DayOfMonth == monthDays[date.Month-1]
	}
	var identity native.History
	var capture v3AReadCapture
	opened := false
	previous := s.preview
	s.preview = func(before, after v3.State, trace *v3.Trace) {
		if previous != nil {
			previous(before, after, trace)
		}
		if opened && wanted(int(after.Day)) {
			capture = v3AReadCapture{before: before, after: after, trace: trace}
		} else {
			capture = v3AReadCapture{}
		}
	}
	detach := func() { s.preview = previous }
	publish := func(material v3AReadCapture, receipt model.DayReceipt, anchor chronos.PrefixAnchor) {
		result := V3AReadPublication{Day: receipt.Day, StateSHA256: receipt.StateSHA256, Anchor: anchor}
		result.Err = s.publishV3ARead(dir, &index, material, identity, receipt, anchor, &result)
		if report != nil {
			report(result)
		}
	}
	return native.PaceHooks{
		Opened: func(history native.History) error {
			if len(history.Days) != from || len(history.Cuts) != from+1 || history.Head != history.Cuts[from] {
				return errors.New("earth V3-A read publisher: opened history differs from the requested starting cut")
			}
			identity = native.History{AionID: history.AionID, WorldHash: history.WorldHash, RunID: history.RunID}
			index.AionID, index.WorldHash, index.RunID = history.AionID, history.WorldHash, history.RunID
			opened = true
			if from == 0 {
				birth := v3AReadCapture{before: s.initial, after: s.initial}
				publish(birth, history.Initial, history.Cuts[0])
			}
			return nil
		},
		Committed: func(receipt model.DayReceipt, anchor chronos.PrefixAnchor) error {
			if wanted(receipt.Day) {
				publish(capture, receipt, anchor)
				capture = v3AReadCapture{}
			}
			return nil
		},
	}, detach, nil
}

func (s *v3Clock) publishV3ARead(dir string, published *v3AExportIndex, capture v3AReadCapture, identity native.History,
	receipt model.DayReceipt, anchor chronos.PrefixAnchor, result *V3AReadPublication) error {
	if len(published.Frames) > 0 && receipt.Day <= published.HeadDay {
		return errors.New("earth V3-A read publisher: can only extend the published cut")
	}
	// The display stream is not a second copy of every terrain bucket.
	frame, err := s.v3AReadFrame(capture, identity, receipt, anchor, false)
	if err != nil {
		return err
	}
	file, sha, err := writeV3Immutable(dir, fmt.Sprintf("day-%06d-", receipt.Day), ".jsonl.gz", func(w io.Writer) error {
		compressed, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
		if err != nil {
			return err
		}
		batch := bufio.NewWriterSize(compressed, 64<<10)
		return errors.Join(writeV3AReadRecords(batch, frame), batch.Flush(), compressed.Close())
	})
	if err != nil {
		return err
	}
	next := *published
	next.HeadDay, next.HeadAnchor = receipt.Day, anchor
	next.Frames = append(slices.Clone(published.Frames), v3AExportFrame{Day: receipt.Day, Anchor: anchor, StateSHA256: receipt.StateSHA256, File: file, SHA256: sha})
	indexFile, indexSHA, err := writeV3Immutable(dir, "read-set-", ".json", func(w io.Writer) error {
		return json.NewEncoder(w).Encode(next)
	})
	if err != nil {
		return err
	}
	*published = next
	result.IndexPath, result.IndexSHA256 = filepath.Join(dir, indexFile), indexSHA
	return nil
}

// Neither the data file nor its index replaces an existing accepted artifact.
// An index is reported only after both files are complete and synced.
func writeV3Immutable(dir, prefix, suffix string, produce func(io.Writer) error) (file, digest string, err error) {
	temp, err := os.CreateTemp(dir, ".v3-read-*.part")
	if err != nil {
		return "", "", err
	}
	defer os.Remove(temp.Name())
	sum := sha256.New()
	if err := produce(io.MultiWriter(temp, sum)); err != nil {
		return "", "", errors.Join(err, temp.Close())
	}
	if err := errors.Join(temp.Sync(), temp.Close()); err != nil {
		return "", "", err
	}
	digest = hex.EncodeToString(sum.Sum(nil))
	file = prefix + digest + suffix
	path := filepath.Join(dir, file)
	if err := os.Link(temp.Name(), path); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return "", "", err
		}
		existing, err := os.Open(path)
		if err != nil {
			return "", "", err
		}
		check := sha256.New()
		_, err = io.Copy(check, existing)
		if err = errors.Join(err, existing.Close()); err != nil {
			return "", "", err
		}
		if hex.EncodeToString(check.Sum(nil)) != digest {
			return "", "", errors.New("earth V3-A read publisher: existing immutable artifact differs from its contents")
		}
	}
	return file, digest, nil
}
