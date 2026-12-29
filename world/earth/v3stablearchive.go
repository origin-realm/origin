package earth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

const v3StableDrainageDir = "runoff-drainage"

const V3StableDrainageNumericsRecipe = "drainage-numerics-v1"

func (r Runner) NewV3Stable(source V3MaterialDirs, birthDir, selectedBD0 string) (model.DayReceipt, error) {
	return r.NewV3StableRecipe(source, birthDir, selectedBD0, "stable-02")
}

// NewV3StableRecipe selects the equations at birth only. Open/advance/verify
// never consult a caller's recipe, even if the physical day-zero stocks match.
func (r Runner) NewV3StableRecipe(source V3MaterialDirs, birthDir, selectedBD0, recipe string) (model.DayReceipt, error) {
	return r.NewV3StableOpening(source, birthDir, selectedBD0, recipe, "")
}

// NewV3StableOpening only selects the initial physical stocks. An alternative
// birth does not change a single forcing day, horizon, law or gate.
func (r Runner) NewV3StableOpening(source V3MaterialDirs, birthDir, selectedBD0, recipe, warmIce string) (model.DayReceipt, error) {
	return r.newV3Stable(source, birthDir, selectedBD0, recipe, warmIce, "", "", "")
}

// NewV3StableDrainage starts the cold recipe with a verified archive-local copy
// of the pinned static routing table. It never changes the inherited B inputs.
func (r Runner) NewV3StableDrainage(source V3MaterialDirs, birthDir, selectedBD0, drainageDir, drainageSHA string) (model.DayReceipt, error) {
	return r.newV3Stable(source, birthDir, selectedBD0, "drainage-v1", "", drainageDir, drainageSHA, "")
}

// NewV3StableLGM adds an explicitly authored opening to the selected native
// recipe. The archive retains the material, not its path on this computer.
func (r Runner) NewV3StableLGM(source V3MaterialDirs, birthDir, selectedBD0, recipe, drainageDir, drainageSHA, initialState string) (model.DayReceipt, error) {
	if strings.TrimSpace(initialState) == "" {
		return model.DayReceipt{}, fmt.Errorf("earth V3 stable: LGM opening file required")
	}
	return r.newV3Stable(source, birthDir, selectedBD0, recipe, "", drainageDir, drainageSHA, initialState)
}

// NewV3StableDrainageWithNumerics requires the same pinned drainage pack as
// drainage-v1 and records the revised numerics in a separate archive identity.
func (r Runner) NewV3StableDrainageWithNumerics(source V3MaterialDirs, birthDir, selectedBD0, drainageDir, drainageSHA string) (model.DayReceipt, error) {
	return r.newV3Stable(source, birthDir, selectedBD0, V3StableDrainageNumericsRecipe, "", drainageDir, drainageSHA, "")
}

func (r Runner) newV3Stable(source V3MaterialDirs, birthDir, selectedBD0, recipe, warmIce, drainageDir, drainageSHA, initialState string) (model.DayReceipt, error) {
	var revision string
	var drainageFiles []string
	switch recipe {
	case "stable-02":
		revision = v3StableRevision
	case "numerics-v1":
		revision = v3StableNumericsRevision
	case "numerics-v2":
		revision = v3StableNumericsReceiptRevision
	case "berg-v1":
		revision = v3StableBergRevision
	case "snow-v1":
		revision = v3StableLocalSnowRevision
	case "drainage-v1":
		revision = v3StableDrainageRevision
	case V3StableDrainageNumericsRecipe:
		revision = v3StableDrainageNumericsRevision
	case "head-v1":
		revision = v3StableHeadRevision
	case "pond-v1":
		revision = v3StablePondRevision
	default:
		return model.DayReceipt{}, fmt.Errorf("earth V3 stable: unknown -recipe %q; use stable-02, pond-v1, head-v1, snow-v1, berg-v1, numerics-v1, numerics-v2, drainage-v1 or %s at birth", recipe, V3StableDrainageNumericsRecipe)
	}
	if (v3StableParameters{OperatorRevision: revision}).drainage() {
		if err := checkV3StableDrainagePin(drainageSHA); err != nil {
			return model.DayReceipt{}, err
		}
		if strings.TrimSpace(drainageDir) == "" || warmIce != "" {
			return model.DayReceipt{}, fmt.Errorf("earth V3 stable: %s requires its static drainage table and does not accept -warm-ice", recipe)
		}
		var err error
		drainageFiles, err = runoff.DrainageArchiveFiles(drainageDir, drainageSHA)
		if err != nil {
			return model.DayReceipt{}, err
		}
	}
	if !v3CValidBD0(selectedBD0) {
		return model.DayReceipt{}, fmt.Errorf("earth V3 stable: independently selected physical B D0 required")
	}
	out, err := r.resolveOutput()
	if err != nil {
		return model.DayReceipt{}, err
	}
	m, err := loadV3Materials(source)
	if err != nil {
		return model.DayReceipt{}, err
	}
	p, err := v3StableRecipe(m.identity, selectedBD0, revision)
	if err != nil {
		return model.DayReceipt{}, err
	}
	p.DrainageSHA256 = drainageSHA
	var lgmRaw []byte
	if initialState != "" {
		lgmRaw, _, err = readLGMOpening(initialState, m.identity.InputSHA256)
		if err != nil {
			return model.DayReceipt{}, err
		}
		p.InitialStateSHA = v2Digest(lgmRaw)
	}
	if err := p.check(m.identity); err != nil {
		return model.DayReceipt{}, err
	}
	input := m.input
	b, err := loadV3BINMBirth(birthDir, input.Grid)
	if err != nil {
		return model.DayReceipt{}, err
	}
	var ice, proof []byte
	if warmIce != "" {
		ice, err = readOpeningIce(warmIce)
		if err != nil {
			return model.DayReceipt{}, err
		}
		proof, err = prepareWarmProof(m, p, b, ice)
		if err != nil {
			return model.DayReceipt{}, err
		}
		p.bindWarm(v2Digest(proof))
	}
	m = v3Materials{} // Continue from the copied, independently resolved raw packs.

	if err := os.Mkdir(out, 0700); err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth V3 stable: create a new archive: %w", err)
	}
	if err := copyV3Materials(source, v3ArchiveDirs(out), input); err != nil {
		return model.DayReceipt{}, err
	}
	if err := copyMaterials(birthDir, filepath.Join(out, v3BBirthDirectory), v3BBirthManifestFile,
		[]string{v3BPressureFile, v3BVaporFile}); err != nil {
		return model.DayReceipt{}, err
	}
	if p.drainage() {
		if err := copyMaterials(drainageDir, filepath.Join(out, v3StableDrainageDir), "manifest.json", drainageFiles); err != nil {
			return model.DayReceipt{}, err
		}
	}
	if ice != nil {
		if err := os.WriteFile(filepath.Join(out, warmIceName), ice, 0600); err != nil {
			return model.DayReceipt{}, err
		}
		if err := os.WriteFile(filepath.Join(out, warmProofName), proof, 0600); err != nil {
			return model.DayReceipt{}, err
		}
	}
	if lgmRaw != nil {
		if err := os.WriteFile(filepath.Join(out, lgmOpeningFile), lgmRaw, 0600); err != nil {
			return model.DayReceipt{}, err
		}
	}
	body, err := json.Marshal(p)
	if err != nil {
		return model.DayReceipt{}, err
	}
	if err := os.WriteFile(filepath.Join(out, v3StableInputsFile), body, 0600); err != nil {
		return model.DayReceipt{}, err
	}

	clock, _, err := (Runner{Out: out, Workers: r.Workers}).loadV3Stable(false)
	if err != nil {
		return model.DayReceipt{}, err
	}
	if clock.stable.lgm != nil {
		if err := os.WriteFile(filepath.Join(out, lgmOpeningLedgerFile), clock.stable.lgm.body, 0600); err != nil {
			return model.DayReceipt{}, err
		}
	}
	if err := clock.native(out).New(); err != nil {
		return model.DayReceipt{}, err
	}
	return clock.genesis, nil
}

func (r Runner) openV3Stable() (*v3FalloutClock, string, error) {
	return r.loadV3Stable(true)
}

func (r Runner) loadV3Stable(verifyLGM bool) (*v3FalloutClock, string, error) {
	out, err := r.resolveOutput()
	if err != nil {
		return nil, "", err
	}
	if r.JointMask != "" {
		return nil, "", fmt.Errorf("earth V3 stable: reopening may not substitute the archive's geometry")
	}
	p, parameterSHA, err := readV3StableParameters(out)
	if err != nil {
		return nil, "", err
	}
	if p.drainage() {
		if err := checkV3StableDrainagePin(p.DrainageSHA256); err != nil {
			return nil, "", err
		}
	}
	m, err := loadV3Materials(v3ArchiveDirs(out))
	if err != nil {
		return nil, "", err
	}
	if err := p.check(m.identity); err != nil {
		return nil, "", err
	}
	b, err := loadV3BINMBirth(filepath.Join(out, v3BBirthDirectory), m.input.Grid)
	if err != nil {
		return nil, "", err
	}
	var warm []byte
	if p.WarmRecipe != "" {
		warm, err = readOpeningIce(filepath.Join(out, warmIceName))
		if err != nil {
			return nil, "", err
		}
		proof, err := os.ReadFile(filepath.Join(out, warmProofName))
		if err != nil {
			return nil, "", err
		}
		if v2Digest(proof) != p.WarmProofSHA {
			return nil, "", fmt.Errorf("earth stable: altered D0 certificate; restore the original %s", warmProofName)
		}
	}
	var lgm *lgmOpening
	if p.InitialStateSHA != "" {
		raw, initial, err := readLGMOpening(filepath.Join(out, lgmOpeningFile), m.identity.InputSHA256)
		if err != nil {
			return nil, "", err
		}
		if v2Digest(raw) != p.InitialStateSHA {
			return nil, "", fmt.Errorf("earth V3 stable: changed archived LGM opening material")
		}
		lgm = initial
	}
	clock, err := compileV3Stable(m, p, parameterSHA, b, warm, filepath.Join(out, v3StableDrainageDir), lgm)
	if err != nil {
		return nil, "", err
	}
	if verifyLGM && clock.stable.lgm != nil {
		if err := clock.stable.lgm.verifyFile(filepath.Join(out, lgmOpeningLedgerFile)); err != nil {
			return nil, "", err
		}
	}
	return clock, out, err
}

func readV3StableParameters(dir string) (v3StableParameters, string, error) {
	var p v3StableParameters
	body, err := os.ReadFile(filepath.Join(dir, v3StableInputsFile))
	if err != nil {
		return p, "", err
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return p, "", err
	}
	canonical, err := json.Marshal(p)
	if err != nil || !bytes.Equal(body, canonical) {
		return p, "", fmt.Errorf("earth V3 stable: archive uses a different native identity")
	}
	return p, v2Digest(body), nil
}

func (r Runner) AdvanceV3Stable(ctx context.Context, from, until int, filmPath string,
	report func(V3CWaterPublication), reportLimits func(V3FalloutLimitsDay, error)) (model.DayReceipt, error) {
	clock, out, err := r.openV3Stable()
	if err != nil {
		return model.DayReceipt{}, err
	}
	if filmPath == "" || report == nil || reportLimits == nil {
		return model.DayReceipt{}, fmt.Errorf("earth V3 stable: native progression requires the true daily film and bounded observation outputs")
	}
	return clock.advance(ctx, out, from, until, filmPath, report, reportLimits)
}

func (r Runner) VerifyV3Stable() (native.History, error) {
	clock, out, err := r.openV3Stable()
	if err != nil {
		return native.History{}, err
	}
	return clock.native(out).Verify()
}

// RecoverV3Stable uses the managed recovery boundary. It may settle a
// complete attempt or drive an OPEN never started, not retry a partial one.
func (r Runner) RecoverV3Stable(day int) (model.DayReceipt, error) {
	s, out, err := r.openV3Stable()
	if err != nil {
		return model.DayReceipt{}, err
	}
	d, err := s.native(out).Recover(day)
	if err != nil {
		return d, fmt.Errorf("earth stable: cannot recover D%d; verify the named open day and keep any incomplete STARTED attempt held: %w", day, err)
	}
	return d, nil
}
