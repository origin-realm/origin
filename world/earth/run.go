package earth

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/checkpoint"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/ocean"
)

const (
	inputDirectory      = "sources"
	maskDirectory       = "joint-mask"
	checkpointDirectory = "checkpoints"
	maxRunDays          = 36_500
)

// Runner is the offline operator. New copies two verified local sources into
// the new archive; later calls use only the copy pinned in the same Realm.
type Runner struct {
	Out       string
	Workers   int
	JointMask string // New only; blank uses the explicitly labeled fallback geometry.
}

type Source struct {
	ManifestSHA256    string                 `json:"manifest_sha256"`
	JointMaskSHA256   string                 `json:"joint_mask_sha256"`
	JointSourceSHA256 string                 `json:"joint_source_sha256"`
	InputSHA256       string                 `json:"input_sha256"`
	IcePartition      string                 `json:"ice_partition"`
	Inputs            []ocean.FieldAudit     `json:"inputs"`
	JointInputs       []ocean.FieldAudit     `json:"joint_inputs"`
	Diagnostics       ocean.InputDiagnostics `json:"input_diagnostics"`
}

type Verification struct {
	Schema              string               `json:"schema"`
	GoVersion           string               `json:"go_version"`
	Coordinates         Coordinates          `json:"coordinates"`
	SecondsPerDay       int64                `json:"seconds_per_day"`
	Source              Source               `json:"source"`
	Initial             model.DayReceipt     `json:"initial"`
	Days                []model.DayReceipt   `json:"days"`
	Bands               []model.Band         `json:"bands"`
	Final               model.DayReceipt     `json:"final"`
	VerifiedArchiveHead chronos.PrefixAnchor `json:"verified_archive_head"`
	InitialSeedHalfKgC  int64                `json:"initial_seed_remainder_half_kg_c"`
}

type archive struct {
	out    string
	source Source
	sim    *simulation
	native native.Runner
}

func (r Runner) resolveOutput() (string, error) {
	if r.Out == "" {
		return "", errors.New("earth: an archive directory is required")
	}
	return filepath.Abs(r.Out)
}

func sourceIdentity(input *ocean.Inputs) Source {
	binding := sha256.Sum256([]byte("soliii-globe-inputs/v1\n" + input.ManifestSHA256 + "\n" + input.JointMaskSHA256 + "\n"))
	return Source{
		ManifestSHA256: input.ManifestSHA256, JointMaskSHA256: input.JointMaskSHA256,
		JointSourceSHA256: input.JointSourceSHA256, InputSHA256: hex.EncodeToString(binding[:]),
		IcePartition: input.IcePartition, Diagnostics: input.Diagnostics,
		Inputs: input.FieldAudits, JointInputs: input.JointFieldAudits,
	}
}

func compileArchive(out string, input *ocean.Inputs, workers, captureDay int, bands bool) (*archive, error) {
	sim, err := newSimulation(input, workers, captureDay, bands)
	if err != nil {
		return nil, err
	}
	a := &archive{out: out, source: sourceIdentity(input), sim: sim}
	a.native = native.Runner{
		Out: out, ManifestSHA256: a.source.InputSHA256, Limit: maxRunDays,
		Initial: sim.first, Step: sim.step, OnSettled: a.checkMonthEnd,
	}
	return a, nil
}

func (r Runner) New(inputDir string) (model.DayReceipt, error) {
	out, err := r.resolveOutput()
	if err != nil {
		return model.DayReceipt{}, err
	}
	input, err := ocean.LoadWithMask(inputDir, r.JointMask)
	if err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth: validate input: %w", err)
	}
	if err := os.Mkdir(out, 0700); err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth: create new archive: %w", err)
	}
	localInput := filepath.Join(out, inputDirectory)
	if err := copyMaterials(inputDir, localInput, ocean.ManifestFile, input.Files); err != nil {
		return model.DayReceipt{}, err
	}
	var localMask string
	if r.JointMask != "" {
		localMask = filepath.Join(out, maskDirectory)
		if err := copyMaterials(r.JointMask, localMask, ocean.JointMaskManifestFile, input.MaskFiles); err != nil {
			return model.DayReceipt{}, err
		}
	}
	local, err := ocean.LoadWithMask(localInput, localMask)
	if err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth: recheck archived materials: %w", err)
	}
	if local.ManifestSHA256 != input.ManifestSHA256 || local.JointMaskSHA256 != input.JointMaskSHA256 {
		return model.DayReceipt{}, errors.New("earth: inputs changed while copying the archive")
	}
	a, err := compileArchive(out, local, r.Workers, -1, false)
	if err != nil {
		return model.DayReceipt{}, err
	}
	if err := a.native.New(); err != nil {
		return model.DayReceipt{}, err
	}
	return a.sim.first, a.checkpoint(a.sim.first)
}

func (r Runner) open(captureDay int, bands bool) (*archive, error) {
	out, err := r.resolveOutput()
	if err != nil {
		return nil, err
	}
	if r.JointMask != "" {
		return nil, errors.New("earth: joint-mask can only be selected on creation")
	}
	maskDir := filepath.Join(out, maskDirectory)
	if info, err := os.Stat(maskDir); errors.Is(err, os.ErrNotExist) {
		maskDir = ""
	} else if err != nil {
		return nil, err
	} else if !info.IsDir() {
		return nil, errors.New("earth: archived joint-mask is not a directory")
	}
	input, err := ocean.LoadWithMask(filepath.Join(out, inputDirectory), maskDir)
	if err != nil {
		return nil, fmt.Errorf("earth: validate archived sources: %w", err)
	}
	return compileArchive(out, input, r.Workers, captureDay, bands)
}

func (r Runner) Advance(from, until int) (model.DayReceipt, error) {
	a, err := r.open(-1, false)
	if err != nil {
		return model.DayReceipt{}, err
	}
	done, err := a.native.Advance(from, until)
	if err != nil {
		return done, err
	}
	return done, a.checkpoint(done)
}

func (r Runner) Recover(day int) (model.DayReceipt, error) {
	a, err := r.open(-1, false)
	if err != nil {
		return model.DayReceipt{}, err
	}
	done, err := a.native.Recover(day)
	if err != nil {
		return done, err
	}
	return done, a.checkpoint(done)
}

func (r Runner) Verify() (Verification, error) {
	a, err := r.open(-1, true)
	if err != nil {
		return Verification{}, err
	}
	history, err := a.native.Verify()
	if err != nil {
		return Verification{}, err
	}
	return Verification{
		Schema: "soliii.globe.verify.v1", GoVersion: runtime.Version(),
		Coordinates: coordinatesFor(a.sim.input.Grid), SecondsPerDay: model.SecondsPerDay,
		Source: a.source, Initial: history.Initial, Days: history.Days,
		Bands: a.sim.bands.Report(), Final: a.sim.receipt, VerifiedArchiveHead: history.Head,
		InitialSeedHalfKgC: a.sim.seedHalfKg,
	}, nil
}

func (a *archive) checkMonthEnd(receipt model.DayReceipt) error {
	date := calendarFor(receipt.Day)
	if date.DayOfMonth != monthDays[date.Month-1] {
		return nil
	}
	return a.checkpoint(receipt)
}

func (a *archive) checkpoint(receipt model.DayReceipt) error {
	if receipt.Day != a.sim.receipt.Day || receipt.StateSHA256 != a.sim.receipt.StateSHA256 {
		return errors.New("earth: won't cache a state that does not match the native receipt")
	}
	digest, err := checkpoint.Write(filepath.Join(a.out, checkpointDirectory), receipt.Day, a.source.InputSHA256, a.sim.current)
	if err != nil {
		return fmt.Errorf("earth: day %d is committed, but creating its optional checkpoint failed: %w", receipt.Day, err)
	}
	if digest != receipt.StateSHA256 {
		return errors.New("earth: written checkpoint does not match verified state digest")
	}
	return nil
}

func copyMaterials(from, to, manifest string, payloads []string) error {
	if err := os.Mkdir(to, 0700); err != nil {
		return err
	}
	for _, name := range append(slices.Clone(payloads), manifest) {
		if filepath.Base(name) != name || name == "." || name == ".." || name == "" {
			return fmt.Errorf("earth: invalid source basename %q", name)
		}
		if err := copyMaterial(filepath.Join(from, name), filepath.Join(to, name)); err != nil {
			return fmt.Errorf("earth: copy source %q: %w", name, err)
		}
	}
	return nil
}

func copyMaterial(from, to string) (err error) {
	source, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	destination, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, destination.Close()) }()
	if _, err := io.Copy(destination, source); err != nil {
		return err
	}
	return destination.Sync()
}
