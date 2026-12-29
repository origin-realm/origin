package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/internal/atlasscratch"
	"github.com/origin-realm/origin/internal/legacyworld"
	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/tekton/inspector"
	"github.com/origin-realm/origin/world/runauthority"
)

const (
	journalName    = "chronos.jsonl"
	momentsName    = "moments.jsonl"
	residentName   = "world.jsonl"
	operationsName = "operations.jsonl"
	controlName    = "authority.v1.jsonl"
	framesName     = "moments.v1.jsonl"
)

// A runtime companion outside the receipt can change how the host opens the copy.
func checkCopyCompanions(dir string, names []string) error {
	var companions []string
	switch names[0] {
	case journalName:
		companions = []string{momentsName}
	case residentName:
		companions = []string{operationsName, controlName, framesName}
	}
	for _, name := range companions {
		if slices.Contains(names, name) {
			continue
		}
		_, err := os.Lstat(filepath.Join(dir, name))
		if err == nil {
			return fmt.Errorf("unexpected companion %s in copy; use a clean copy or supply its matching source journals", name)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (o *compatOptions) resolve() error {
	info, err := os.Stat(o.source)
	if err != nil {
		return err
	}
	if info.IsDir() {
		var found string
		for _, names := range [][]string{
			{journalName, residentName, "scratch.jsonl", "shard.jsonl"},
			{atlasOutboxName, dlcRegistryName},
		} {
			for _, name := range names {
				path := filepath.Join(o.source, name)
				if _, err := os.Stat(path); err == nil {
					if found != "" {
						return errors.New("multiple journals: select -ledger FILE explicitly")
					}
					found = path
				} else if !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
			if found != "" {
				break
			}
		}
		if found == "" {
			return fmt.Errorf("%s: no recognized journal filename; select -ledger FILE (required for legacy Genesis Ignite ledgers)", o.source)
		}
		o.source = found
	}
	switch filepath.Base(o.source) {
	case operationsName, controlName, framesName:
		o.requestedControl = filepath.Base(o.source)
		o.source = filepath.Join(filepath.Dir(o.source), residentName)
	case momentsName:
		if o.moments != "" && filepath.Clean(o.source) != filepath.Clean(o.moments) {
			return errors.New("do not name two different moment journals")
		}
		o.requestedControl = momentsName
		o.source = filepath.Join(filepath.Dir(o.source), journalName)
	}
	return nil
}

// Hash exactly what was read. The copy and its digest are made in one pass.
// The kernel still has to accept any paired receipts under the original law.
func meterFile(source string, writer io.Writer) (result fileSeal, err error) {
	err = chronos.WithJournalReadOwnership(source, func() (err error) {
		f, err := os.Open(source)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, f.Close()) }()
		before, err := f.Stat()
		if err != nil {
			return err
		}
		h := sha256.New()
		size, err := io.Copy(io.MultiWriter(h, writer), f)
		if err != nil {
			return err
		}
		after, err := f.Stat()
		if err != nil {
			return err
		}
		if !before.Mode().IsRegular() || size != before.Size() || size != after.Size() || !before.ModTime().Equal(after.ModTime()) {
			return chronos.ErrJournalChanged
		}
		result = fileSeal{filepath.Base(source), size, spec.Hash(fmt.Sprintf("sha256:%x", h.Sum(nil)))}
		return nil
	})
	return result, err
}

func sealFile(path string) (fileSeal, error) { return meterFile(path, io.Discard) }

func copyFile(source, target string) (fileSeal, error) {
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fileSeal{}, err
	}
	seal, err := meterFile(source, out)
	err = errors.Join(err, out.Sync(), out.Close())
	if err != nil {
		_ = os.Remove(target)
	}
	return seal, err
}

func firstRecord(path string) (map[string]json.RawMessage, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := bufio.NewReader(io.LimitReader(f, chronos.VERSE_LIMIT_BYTES+3)).ReadBytes('\n')
	if err != nil {
		return nil, fmt.Errorf("line 1: expected a complete JSON record with newline: %w", err)
	}
	var row map[string]json.RawMessage
	if err := json.Unmarshal(raw, &row); err != nil {
		return nil, fmt.Errorf("line 1: %w", err)
	}
	return row, nil
}

func (o compatOptions) read(dir string, r *compatReport) ([]string, error) {
	var header map[string]json.RawMessage
	err := chronos.WithJournalReadOwnership(o.source, func() (e error) {
		header, e = firstRecord(o.source)
		return e
	})
	if err != nil {
		return nil, err
	}
	if format := auxJournalFormat(header); format != "" {
		return o.readAuxJournal(dir, format, r)
	}
	if looksLikeIgnite(header) {
		return o.readIgniteBook(dir, r)
	}
	var version string
	if json.Unmarshal(header["version"], &version) == nil && (version == lab1 || version == lab2) {
		return o.readLab(dir, version, r)
	}
	if string(header["schema"]) == `"atlas.scratch/1"` {
		if o.steps != 0 || o.events != "" || o.aion != "" || o.resident != "" || o.moments != "" {
			return nil, errors.New("ATLAS observations are not world events; omit continuation and world options")
		}
		return o.readScratch(dir, r)
	}
	name := journalName
	if filepath.Base(o.source) == residentName {
		name = residentName
	}
	dest := filepath.Join(dir, name)
	stone, conversion, err := chronos.TranscribeJournal(o.source, dest)
	r.JournalConversion = conversion
	if err != nil {
		return nil, err
	}
	names := []string{name}
	r.Checks = append(r.Checks, "Chronos read back")
	if stone.Count() != 0 {
		view := inspector.FromLedger(stone, dest)
		if view == nil {
			return nil, errors.New("cannot reconstruct legacy decrees")
		}
		if issues := view.Audit(); len(issues) > 0 {
			for _, issue := range issues {
				if issue.Kind != inspector.FINDING_SCAR_ON_ABSENT {
					return nil, fmt.Errorf("legacy continuity: %s at moment %d", issue.Kind, issue.Moment)
				}
			}
			r.Limitations = append(r.Limitations, "component history lacks a founding decree; cannot reconstruct initial entities")
		} else {
			r.Checks = append(r.Checks, "legacy ancestry, time and delta continuity")
		}
		if o.steps > 0 {
			path := filepath.Join(dir, "continued.jsonl")
			var move legacyworld.Report
			if o.check == "" {
				move, err = legacyworld.Continue(dest, path, o.world, o.steps)
			} else {
				if _, err = copyFile(filepath.Join(o.check, "continued.jsonl"), path); err == nil {
					move, err = legacyworld.Verify(dest, path, o.world)
				}
			}
			if err != nil {
				return nil, err
			}
			if move.ContinuedDecrees != o.steps {
				return nil, fmt.Errorf("expected %d new steps, found %d", o.steps, move.ContinuedDecrees)
			}
			r.Motion = &move
			names = append(names, "continued.jsonl")
			r.Checks = append(r.Checks, "legacy prefix + new exploration steps")
		}
	}
	if stone.DeedCount() == 0 {
		if o.events != "" || o.moments != "" || o.aion != "" || o.resident != "" {
			return nil, errors.New("legacy Will/Delta records: omit Realm options; use -steps and -world for exploration")
		}
		return names, nil
	}
	if o.steps != 0 {
		return nil, errors.New("Realm histories cannot use legacy exploration")
	}
	if stone.Count() != 0 {
		r.Limitations = append(r.Limitations, "mixed legacy and Realm records are separate histories; not a single resumable run")
	}
	if name == residentName {
		names, err = o.authority(dir, names, stone, r)
		if err != nil {
			return nil, err
		}
		other := filepath.Join(filepath.Dir(o.source), operationsName)
		if _, err := os.Stat(other); err == nil {
			if len(names) > 1 {
				return nil, errors.New("both resident and run authority controls: use an unmixed installation")
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(other), "OWNER")); !errors.Is(err, os.ErrNotExist) {
				return nil, errors.New("resident installation may be active: stop its owner before copying the pair")
			}
			control, err := copyFile(other, filepath.Join(dir, operationsName))
			if err != nil {
				return nil, err
			}
			r.Companion = &control
			diagnosis, err := supervision.Inspect(dir)
			if err != nil {
				return nil, fmt.Errorf("operations.jsonl: %w", err)
			}
			if diagnosis.Hold != nil || diagnosis.HistoryCount != stone.DeedCount() {
				return nil, errors.New("operations.jsonl: held or inconsistent world cut")
			}
			first, err := firstRecord(filepath.Join(dir, operationsName))
			if err != nil {
				return nil, err
			}
			r.OperationsVersion = 1
			if raw := first["store_version"]; raw != nil {
				if err := json.Unmarshal(raw, &r.OperationsVersion); err != nil || r.OperationsVersion == 0 {
					return nil, errors.New("operations.jsonl: invalid store version")
				}
			}
			r.Checks = append(r.Checks, fmt.Sprintf("resident operations/v%d and world acknowledgements", r.OperationsVersion))
			names = append(names, operationsName)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	return o.replayRealm(dir, stone, names, r)
}

func (o compatOptions) authority(dir string, names []string, stone *chronos.Ledger, r *compatReport) ([]string, error) {
	base := filepath.Dir(o.source)
	_, a := os.Stat(filepath.Join(base, controlName))
	_, b := os.Stat(filepath.Join(base, framesName))
	if errors.Is(a, os.ErrNotExist) && errors.Is(b, os.ErrNotExist) {
		return names, nil
	}
	if err := errors.Join(a, b); err != nil {
		return nil, fmt.Errorf("expected world.jsonl with both %s and %s: %w", controlName, framesName, err)
	}
	for _, name := range []string{controlName, framesName} {
		if _, err := copyFile(filepath.Join(base, name), filepath.Join(dir, name)); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	control, err := os.Open(filepath.Join(dir, controlName))
	if err != nil {
		return nil, err
	}
	defer control.Close()
	frames, err := os.Open(filepath.Join(dir, framesName))
	if err != nil {
		return nil, err
	}
	defer frames.Close()
	world, err := os.Open(filepath.Join(dir, residentName))
	if err != nil {
		return nil, err
	}
	defer world.Close()
	if err := runauthority.InspectArchivedLinks(control, frames, world, stone); err != nil {
		return nil, err
	}
	r.Checks = append(r.Checks, "origin.run.authority/1 chain + origin.kernel.moments/1 physical settlement links")
	r.Limitations = append(r.Limitations, "archived controls only: use the pinned original installation for full managed replay and authority")
	return names, nil
}

func (o compatOptions) readScratch(dir string, r *compatReport) ([]string, error) {
	const name = "scratch.jsonl"
	path := filepath.Join(dir, name)
	seal, err := copyFile(o.source, path)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	count, err := atlasscratch.Verify(f)
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	r.JournalConversion = unchanged(seal)
	r.Formats["atlas.scratch/1"] = count
	r.Checks = []string{"ATLAS observation chain only (not world verdicts)"}
	return []string{name}, nil
}

func unchanged(seal fileSeal) chronos.JournalConversion {
	return chronos.JournalConversion{Converter: "origin-replay/1", SourceBytes: seal.Bytes, JournalBytes: seal.Bytes, SourceSHA256: seal.SHA256, JournalSHA256: seal.SHA256, Formats: map[string]int{}, Notes: []chronos.ConversionNote{}}
}
