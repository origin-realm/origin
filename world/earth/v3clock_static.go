package earth

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/world/earth/checkpoint"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

type v3ClockRestore struct {
	state            cloudfallout.State
	genesis, receipt model.DayReceipt
	physicalD0SHA    string
	openingSchema    string
	lgm              *lgmSealedOpening
}

func checkV3ClockProfile(p v3StableParameters) error {
	if p.OperatorRevision != v3StableDrainageNumericsRevision || p.InitialStateSHA == "" || p.WarmRecipe != "" {
		return fmt.Errorf("earth clock: need archive recipe %s (operator %s) with a pinned LGM opening", V3StableDrainageNumericsRecipe, v3StableDrainageNumericsRevision)
	}
	return nil
}

func v3ClockBind(m v3Materials, p v3StableParameters, physicsSHA, ledgerSHA string, version v3ClockOpeningVersion) (v3ClockBinding, error) {
	grid, err := json.Marshal(m.input.Grid)
	if err != nil {
		return v3ClockBinding{}, err
	}
	climate, err := json.Marshal(p.Atmosphere.InheritedB.InheritedA.Climate)
	if err != nil {
		return v3ClockBinding{}, err
	}
	binding := v3ClockBinding{
		Grid: lgmOpeningGrid, GridSHA: v2Digest(grid), Material: m.identity, BirthMaterialSHA: v3BINMBirthSHA,
		SolarSHA:    v2Digest(append([]byte("earth V3-C-stable latitude-band daily solar/1\n"), climate...)),
		DrainageSHA: p.DrainageSHA256, Recipe: V3StableDrainageNumericsRecipe, OperatorRevision: p.OperatorRevision,
		PhysicsSHA: physicsSHA, InitialStateSHA: p.InitialStateSHA, OpeningLedgerSHA: ledgerSHA, CarryBasis: v3ClockCarryUnits,
	}
	if version == v3ClockOpeningV2 {
		binding.OpeningSchema, binding.LedgerSchema = version.openingSchema, version.ledgerSchema
	}
	return binding, nil
}

// The pinned D0 opening ledger supplies only its two reference inventory
// totals and the opening identity (needed by daily receipts and cloud
// columns). Restoring does not read a D0 physical state or re-apply the opening.
func readV3ClockOpeningLedger(dir string, p v3StableParameters, capsule v3ClockCapsule) (*lgmSealedOpening, string, error) {
	body, err := readV3ClockFile(filepath.Join(dir, lgmOpeningLedgerFile), lgmOpeningLimit)
	if err != nil {
		return nil, "", err
	}
	digest := v2Digest(body)
	var ledger lgmOpeningLedger
	if digest != capsule.Binding.OpeningLedgerSHA {
		return nil, "", fmt.Errorf("earth clock: opening ledger differs from the pinned capsule")
	}
	if err := json.Unmarshal(body, &ledger); err != nil {
		return nil, "", err
	}
	genesis := capsule.Native.Initial
	if ledger.Schema != capsule.Binding.openingVersion().ledgerSchema || ledger.EpochID != lgmOpeningEpoch ||
		ledger.ElapsedUS != "0" || ledger.Calendar != "365_day" || ledger.InitialStateSHA != p.InitialStateSHA ||
		ledger.InheritedBD0 != p.Atmosphere.BPhysicalD0SHA256 || !v3CValidBD0(ledger.PhysicalStateSHA) ||
		ledger.NativeStateSHA != genesis.StateSHA256 {
		return nil, "", fmt.Errorf("earth clock: incompatible opening ledger schema or native genesis receipt")
	}
	sealed := &lgmSealedOpening{digest: digest, sourceSHA: p.InitialStateSHA,
		fixedGroundedKg: ledger.Totals.FixedGroundedKg, fixedJ: ledger.Totals.FixedGroundedJ}
	budget := genesis.Budget
	budget.Process = nil
	if err := sealed.annotate(&budget); err != nil {
		return nil, "", err
	}
	for key, value := range budget.Process {
		if genesis.Budget.Process[key] != value {
			return nil, "", fmt.Errorf("earth clock: genesis differs from opening ledger at %s", key)
		}
	}
	return sealed, ledger.PhysicalStateSHA, nil
}

func readV3ClockOpeningVersion(dir string, p v3StableParameters, inputSHA string) (v3ClockOpeningVersion, error) {
	raw, opening, err := readLGMOpening(filepath.Join(dir, lgmOpeningFile), inputSHA)
	if err != nil {
		return v3ClockOpeningVersion{}, err
	}
	if v2Digest(raw) != p.InitialStateSHA {
		return v3ClockOpeningVersion{}, fmt.Errorf("earth clock: changed LGM opening material")
	}
	switch opening.Schema {
	case v3ClockOpeningV1.openingSchema:
		return v3ClockOpeningV1, nil
	case v3ClockOpeningV2.openingSchema:
		return v3ClockOpeningV2, v3ClockOpeningV2.checkPins(p.InitialStateSHA, p.DrainageSHA256)
	default:
		return v3ClockOpeningVersion{}, fmt.Errorf("earth clock: unsupported LGM opening schema %q", opening.Schema)
	}
}

func checkV3ClockOpening(dir string, p v3StableParameters, inputSHA string, expected v3ClockOpeningVersion) error {
	version, err := readV3ClockOpeningVersion(dir, p, inputSHA)
	if err != nil {
		return err
	}
	if version != expected {
		return fmt.Errorf("earth clock: static opening schema differs from the capsule opening version")
	}
	return nil
}

func readV3ClockFile(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("earth clock: %s is not a bounded regular file", filepath.Base(path))
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != info.Size() || len(data) == 0 {
		return nil, fmt.Errorf("earth clock: %s empty or changed size during read", filepath.Base(path))
	}
	return data, nil
}

func (b *v3ClockBooks) forEach(out string, f func(string, *v3ClockBook) error) error {
	for _, entry := range []struct {
		name string
		book *v3ClockBook
	}{{"aion.json", &b.Aion}, {"world.jsonl", &b.World}, {"moments.jsonl", &b.Moments}} {
		if err := f(filepath.Join(out, entry.name), entry.book); err != nil {
			return err
		}
	}
	return nil
}

func collectV3ClockBooks(out string) (v3ClockBooks, error) {
	var books v3ClockBooks
	err := books.forEach(out, func(path string, book *v3ClockBook) error {
		body, err := readV3ClockFile(path, checkpoint.MaxClockBytes)
		if err != nil {
			return err
		}
		*book = v3ClockBook{SHA256: v2Digest(body), Bytes: body}
		return nil
	})
	return books, err
}

func installV3ClockBooks(out string, books v3ClockBooks) error {
	return books.forEach(out, func(path string, book *v3ClockBook) error {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = file.Write(book.Bytes)
		if err == nil {
			err = file.Sync()
		}
		closeErr := file.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		body, err := readV3ClockFile(path, int64(len(book.Bytes)))
		if err != nil {
			return err
		}
		if !bytes.Equal(body, book.Bytes) || v2Digest(body) != book.SHA256 {
			return fmt.Errorf("earth clock: installed native book differs from pinned copy")
		}
		return nil
	})
}

func copyV3ClockStatic(static, out string, input *ocean.Inputs, p v3StableParameters) error {
	if err := copyV3Materials(v3ArchiveDirs(static), v3ArchiveDirs(out), input); err != nil {
		return err
	}
	if err := copyMaterials(filepath.Join(static, v3BBirthDirectory), filepath.Join(out, v3BBirthDirectory),
		v3BBirthManifestFile, []string{v3BPressureFile, v3BVaporFile}); err != nil {
		return err
	}
	drainage := filepath.Join(static, v3StableDrainageDir)
	files, err := runoff.DrainageArchiveFiles(drainage, p.DrainageSHA256)
	if err != nil {
		return err
	}
	if err := copyMaterials(drainage, filepath.Join(out, v3StableDrainageDir), "manifest.json", files); err != nil {
		return err
	}
	for _, name := range []string{v3StableInputsFile, lgmOpeningFile, lgmOpeningLedgerFile} {
		if err := copyMaterial(filepath.Join(static, name), filepath.Join(out, name)); err != nil {
			return err
		}
	}
	return nil
}
