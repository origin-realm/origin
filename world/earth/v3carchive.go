package earth

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

const v3CInputsFile = "physics-v3-c.json"
const v3COperatorRevision = "inm-v3-c-january-reversible-cloud-retain-net-audit-2"

type v3CParameters struct {
	OperatorRevision      string        `json:"operator_revision"`
	InheritedB            v3BParameters `json:"inherited_b"`
	BPhysicalD0SHA256     string        `json:"b_physical_d0_sha256"`
	CloudProfileID        string        `json:"cloud_profile_id"`
	CloudSourceSHA256     string        `json:"cloud_source_sha256"`
	AirWindowRecipeSHA256 string        `json:"air_window_recipe_sha256"`
	FalloutPolicyID       string        `json:"fallout_policy_id"`
}

func v3CProfile(material v3MaterialIdentity, bD0 string) v3CParameters {
	return v3CParameters{
		OperatorRevision: v3COperatorRevision, InheritedB: v3BProfile(material), BPhysicalD0SHA256: bD0,
		CloudProfileID: cloud.ProfileID, CloudSourceSHA256: v3CCloudSourceSHA256,
		AirWindowRecipeSHA256: cloudc.CWindowRecipeSHA256(), FalloutPolicyID: cloudc.RetainFalloutPolicy,
	}
}

func v3CValidBD0(digest string) bool {
	decoded, err := hex.DecodeString(digest)
	return err == nil && len(decoded) == 32 && digest == strings.ToLower(digest)
}

// NewV3C starts a fresh, separately identified world. The caller selects the
// physical B genesis by an independently held state SHA. No B journal or
// evolved stock is imported, and no cloud is present when the world is born.
func (r Runner) NewV3C(source V3MaterialDirs, birthDir, bD0 string) (_ model.DayReceipt, err error) {
	if !v3CValidBD0(bD0) {
		return model.DayReceipt{}, errors.New("earth V3-C: the independently selected B physical D0 SHA-256 is required")
	}
	out, err := r.resolveOutput()
	if err != nil {
		return model.DayReceipt{}, err
	}
	material, err := loadV3Materials(source)
	if err != nil {
		return model.DayReceipt{}, err
	}
	pinned := v3CProfile(material.identity, bD0)
	input := material.input
	if _, err := loadV3BINMBirth(birthDir, input.Grid); err != nil {
		return model.DayReceipt{}, err
	}
	material = v3Materials{}
	if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = &os.PathError{Op: "new", Path: out, Err: os.ErrExist}
		}
		return model.DayReceipt{}, fmt.Errorf("earth V3-C: create a fresh archive: %w", err)
	}
	stage, err := os.MkdirTemp(filepath.Dir(out), ".earth-v3c-new-")
	if err != nil {
		return model.DayReceipt{}, err
	}
	published := false
	defer func() {
		if !published {
			err = errors.Join(err, os.RemoveAll(stage))
		}
	}()
	if err := copyV3Materials(source, v3ArchiveDirs(stage), input); err != nil {
		return model.DayReceipt{}, err
	}
	if err := copyMaterials(birthDir, filepath.Join(stage, v3BBirthDirectory), v3BBirthManifestFile, []string{v3BPressureFile, v3BVaporFile}); err != nil {
		return model.DayReceipt{}, err
	}
	body, err := json.Marshal(pinned)
	if err != nil {
		return model.DayReceipt{}, err
	}
	if err := os.WriteFile(filepath.Join(stage, v3CInputsFile), body, 0600); err != nil {
		return model.DayReceipt{}, err
	}
	// Source directories authorize copying once, never a replacement on open.
	clock, _, err := (Runner{Out: stage, Workers: r.Workers}).openV3C()
	if err != nil {
		return model.DayReceipt{}, err
	}
	if err := clock.native(stage).New(); err != nil {
		return model.DayReceipt{}, err
	}
	if _, err := os.Lstat(out); err == nil {
		return model.DayReceipt{}, &os.PathError{Op: "new", Path: out, Err: os.ErrExist}
	} else if !errors.Is(err, os.ErrNotExist) {
		return model.DayReceipt{}, err
	}
	if err := os.Rename(stage, out); err != nil {
		return model.DayReceipt{}, err
	}
	published = true
	return clock.genesis, nil
}

func (r Runner) openV3C() (*v3CClock, string, error) {
	out, err := r.resolveOutput()
	if err != nil {
		return nil, "", err
	}
	if r.JointMask != "" {
		return nil, "", errors.New("earth V3-C: opening cannot replace archived material")
	}
	body, err := os.ReadFile(filepath.Join(out, v3CInputsFile))
	if err != nil {
		return nil, "", err
	}
	var pinned v3CParameters
	if err := json.Unmarshal(body, &pinned); err != nil {
		return nil, "", err
	}
	canonical, err := json.Marshal(pinned)
	if err != nil || !bytes.Equal(canonical, body) || !v3CValidBD0(pinned.BPhysicalD0SHA256) {
		return nil, "", errors.New("earth V3-C: archive parameter bytes are not canonical")
	}
	if pinned.OperatorRevision != v3COperatorRevision {
		return nil, "", errors.New("earth V3-C: archive uses a different native cloud and audit identity")
	}
	material, err := loadV3Materials(v3ArchiveDirs(out))
	if err != nil {
		return nil, "", err
	}
	if pinned != v3CProfile(material.identity, pinned.BPhysicalD0SHA256) {
		return nil, "", errors.New("earth V3-C: the cloud law or immutable B materials do not match this archive")
	}
	birth, err := loadV3BINMBirth(filepath.Join(out, v3BBirthDirectory), material.input.Grid)
	if err != nil {
		return nil, "", err
	}
	clock, err := compileV3C(material, pinned, v2Digest(body), birth)
	return clock, out, err
}

func (r Runner) AdvanceV3C(ctx context.Context, from, until int) (model.DayReceipt, error) {
	clock, out, err := r.openV3C()
	if err != nil {
		return model.DayReceipt{}, err
	}
	return clock.native(out).Pace(ctx, from, until, time.Nanosecond, native.PaceHooks{})
}

func (r Runner) VerifyV3C() (native.History, error) {
	clock, out, err := r.openV3C()
	if err != nil {
		return native.History{}, err
	}
	return clock.native(out).Verify()
}

func (r Runner) RecoverV3C(day int) (model.DayReceipt, error) {
	clock, out, err := r.openV3C()
	if err != nil {
		return model.DayReceipt{}, err
	}
	return clock.native(out).Recover(day)
}
