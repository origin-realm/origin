package earth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

const v3FalloutInputsFile = "physics-v3-c-fallout.json"
const v3FalloutRevision = "inm-v3-c-january-finite-same-phase-landing-wet-window-audit-3"

type v3FalloutParameters struct {
	OperatorRevision      string        `json:"operator_revision"`
	InheritedB            v3BParameters `json:"inherited_b"`
	BPhysicalD0SHA256     string        `json:"b_physical_d0_sha256"`
	CloudProfileID        string        `json:"cloud_profile_id"`
	CloudSourceSHA256     string        `json:"cloud_source_sha256"`
	AirWindowRecipeSHA256 string        `json:"air_window_recipe_sha256"`
	FalloutRecipeID       string        `json:"fallout_recipe_id"`
	FalloutCodeSHA256     string        `json:"fallout_code_sha256"`
	LandingPolicyID       string        `json:"landing_policy_id"`
	ReceiverCodeSHA256    string        `json:"receiver_code_sha256"`
	WetExtraLiquid        bool          `json:"wet_extra_liquid"`
	WetExtraIce           bool          `json:"wet_extra_ice"`
	ShelfExtraLiquid      bool          `json:"shelf_extra_liquid"`
	ShelfExtraIce         bool          `json:"shelf_extra_ice"`
}

func v3FalloutProfile(material v3MaterialIdentity, bD0 string) v3FalloutParameters {
	return v3FalloutParameters{
		OperatorRevision: v3FalloutRevision, InheritedB: v3BProfile(material), BPhysicalD0SHA256: bD0,
		CloudProfileID: cloud.ProfileID, CloudSourceSHA256: v3CCloudSourceSHA256,
		AirWindowRecipeSHA256: cloudc.CWindowRecipeSHA256(), FalloutRecipeID: cloud.FalloutRecipeV3,
		FalloutCodeSHA256: cloudfallout.LockedFalloutCodeSHA256, LandingPolicyID: cloudfallout.FullLandingPolicy,
		ReceiverCodeSHA256: cloudfallout.LockedReceiverCodeSHA256,
	}
}

// NewV3Fallout is a new first-year contrast. It shares the verified physical B
// birth, not any retained-cloud predecessor, and does not enable the new sea
// or basin hydrology. Wet and shelf cloud receipts can satisfy like-phase
// forcing only; excess over those source requests remains in the atmosphere.
func (r Runner) NewV3Fallout(source V3MaterialDirs, birthDir, bD0 string) (model.DayReceipt, error) {
	if !v3CValidBD0(bD0) {
		return model.DayReceipt{}, errors.New("earth V3 fallout: independently selected B physical D0 digest required")
	}
	out, err := r.resolveOutput()
	if err != nil {
		return model.DayReceipt{}, err
	}
	material, err := loadV3Materials(source)
	if err != nil {
		return model.DayReceipt{}, err
	}
	params := v3FalloutProfile(material.identity, bD0)
	input := material.input
	if _, err := loadV3BINMBirth(birthDir, input.Grid); err != nil {
		return model.DayReceipt{}, err
	}
	material = v3Materials{}
	if err := os.Mkdir(out, 0700); err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth V3 fallout: create a fresh archive: %w", err)
	}
	if err := copyV3Materials(source, v3ArchiveDirs(out), input); err != nil {
		return model.DayReceipt{}, err
	}
	if err := copyMaterials(birthDir, filepath.Join(out, v3BBirthDirectory), v3BBirthManifestFile, []string{v3BPressureFile, v3BVaporFile}); err != nil {
		return model.DayReceipt{}, err
	}
	body, err := json.Marshal(params)
	if err != nil {
		return model.DayReceipt{}, err
	}
	if err := os.WriteFile(filepath.Join(out, v3FalloutInputsFile), body, 0600); err != nil {
		return model.DayReceipt{}, err
	}
	clock, _, err := (Runner{Out: out, Workers: r.Workers}).openV3Fallout()
	if err != nil {
		return model.DayReceipt{}, err
	}
	if err := clock.native(out).New(); err != nil {
		return model.DayReceipt{}, err
	}
	return clock.genesis, nil
}

func (r Runner) openV3Fallout() (*v3FalloutClock, string, error) {
	out, err := r.resolveOutput()
	if err != nil {
		return nil, "", err
	}
	if r.JointMask != "" {
		return nil, "", errors.New("earth V3 fallout: opening cannot substitute archived material")
	}
	body, err := os.ReadFile(filepath.Join(out, v3FalloutInputsFile))
	if err != nil {
		return nil, "", err
	}
	var params v3FalloutParameters
	if err := json.Unmarshal(body, &params); err != nil {
		return nil, "", err
	}
	canonical, err := json.Marshal(params)
	if err != nil || !bytes.Equal(canonical, body) || !v3CValidBD0(params.BPhysicalD0SHA256) {
		return nil, "", errors.New("earth V3 fallout: archive recipe is not canonical")
	}
	if params.OperatorRevision != v3FalloutRevision {
		return nil, "", errors.New("earth V3 fallout: different native identity")
	}
	material, err := loadV3Materials(v3ArchiveDirs(out))
	if err != nil {
		return nil, "", err
	}
	if params != v3FalloutProfile(material.identity, params.BPhysicalD0SHA256) {
		return nil, "", errors.New("earth V3 fallout: archived physics recipe or material differs")
	}
	birth, err := loadV3BINMBirth(filepath.Join(out, v3BBirthDirectory), material.input.Grid)
	if err != nil {
		return nil, "", err
	}
	clock, err := compileV3Fallout(material, params, v2Digest(body), birth)
	return clock, out, err
}

func (r Runner) AdvanceV3Fallout(ctx context.Context, from, until int, filmPath string, report func(V3CWaterPublication),
	reportLimits func(V3FalloutLimitsDay, error)) (model.DayReceipt, error) {
	clock, out, err := r.openV3Fallout()
	if err != nil {
		return model.DayReceipt{}, err
	}
	return clock.advance(ctx, out, from, until, filmPath, report, reportLimits)
}

func (r Runner) VerifyV3Fallout() (native.History, error) {
	clock, out, err := r.openV3Fallout()
	if err != nil {
		return native.History{}, err
	}
	return clock.native(out).Verify()
}

func (r Runner) RecoverV3Fallout(day int) (model.DayReceipt, error) {
	clock, out, err := r.openV3Fallout()
	if err != nil {
		return model.DayReceipt{}, err
	}
	return clock.native(out).Recover(day)
}
