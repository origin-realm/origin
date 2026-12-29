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
)

const v3BInputsFile = "physics-v3-b.json"
const v3BBirthDirectory = "birth-inm-january"

const v3BOperatorRevision = "inm-v3-b-january-ps-prw-first-birth"

type v3BParameters struct {
	OperatorRevision string        `json:"operator_revision"`
	InheritedA       v3AParameters `json:"inherited_a"`
	BirthSHA256      string        `json:"birth_manifest_sha256"`
	DryColumn        string        `json:"dry_column"`
	PressureUse      string        `json:"pressure_use"`
}

func v3BProfile(identity v3MaterialIdentity) v3BParameters {
	return v3BParameters{
		OperatorRevision: v3BOperatorRevision,
		InheritedA:       v3AWholeIceAuditProfile(identity),
		BirthSHA256:      v3BINMBirthSHA,
		DryColumn:        "exact January (surface pressure × full cell area / 9.80665 m/s²) minus column vapor; fixed dry mass for heat and transport",
		PressureUse:      "total January surface pressure is a fixed local bulk-density proxy, not sea-level pressure or a monthly or prognostic driver",
	}
}

// NewV3B only starts an empty new run, not a continuation or migration of A.
func (r Runner) NewV3B(source V3MaterialDirs, birthDir string) (model.DayReceipt, error) {
	out, err := r.resolveOutput()
	if err != nil {
		return model.DayReceipt{}, err
	}
	material, err := loadV3Materials(source)
	if err != nil {
		return model.DayReceipt{}, err
	}
	pinned := v3BProfile(material.identity)
	input := material.input
	if _, err = loadV3BINMBirth(birthDir, input.Grid); err != nil {
		return model.DayReceipt{}, err
	}
	material = v3Materials{}
	if err = os.Mkdir(out, 0700); err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth V3-B: create fresh archive: %w", err)
	}
	archive := v3ArchiveDirs(out)
	if err = copyV3Materials(source, archive, input); err != nil {
		return model.DayReceipt{}, err
	}
	if err = copyMaterials(birthDir, filepath.Join(out, v3BBirthDirectory), v3BBirthManifestFile, []string{v3BPressureFile, v3BVaporFile}); err != nil {
		return model.DayReceipt{}, err
	}
	body, err := json.Marshal(pinned)
	if err != nil {
		return model.DayReceipt{}, err
	}
	if err = os.WriteFile(filepath.Join(out, v3BInputsFile), body, 0600); err != nil {
		return model.DayReceipt{}, err
	}
	// The request's material directories authorize copying at birth only.
	// Reopen the completed material bundle without any replaceable source.
	archived := Runner{Out: out, Workers: r.Workers}
	s, _, err := archived.openV3B()
	if err != nil {
		return model.DayReceipt{}, err
	}
	if err = s.native(out).New(); err != nil {
		return model.DayReceipt{}, err
	}
	return s.genesis, nil
}

func (r Runner) openV3B() (*v3Clock, string, error) {
	out, err := r.resolveOutput()
	if err != nil {
		return nil, "", err
	}
	if r.JointMask != "" {
		return nil, "", errors.New("earth V3-B: reopening cannot replace archived source material")
	}
	body, err := os.ReadFile(filepath.Join(out, v3BInputsFile))
	if err != nil {
		return nil, "", err
	}
	var pinned v3BParameters
	if err = json.Unmarshal(body, &pinned); err != nil {
		return nil, "", err
	}
	canonical, err := json.Marshal(pinned)
	if err != nil || !bytes.Equal(canonical, body) {
		return nil, "", errors.New("earth V3-B: archive parameter bytes are not canonical")
	}
	m, err := loadV3Materials(v3ArchiveDirs(out))
	if err != nil {
		return nil, "", err
	}
	if pinned != v3BProfile(m.identity) {
		return nil, "", errors.New("earth V3-B: the profile or immutable source material does not match the selected world law")
	}
	columns, err := loadV3BINMBirth(filepath.Join(out, v3BBirthDirectory), m.input.Grid)
	if err != nil {
		return nil, "", err
	}
	s, _, err := compileV3B(m, pinned, v2Digest(body), columns, false)
	return s, out, err
}

func (r Runner) AdvanceV3B(ctx context.Context, from, until int) (model.DayReceipt, error) {
	clock, out, err := r.openV3B()
	if err != nil {
		return model.DayReceipt{}, err
	}
	return clock.advance(ctx, out, from, until)
}

// AdvanceV3BObserved observes B's own acknowledged daily physics without
// borrowing A's archive authority or any uncommitted read frame.
func (r Runner) AdvanceV3BObserved(ctx context.Context, from, until int, cells []int, options V3APublicationOptions) (V3AAdvanceEvidence, error) {
	clock, out, err := r.openV3B()
	if err != nil {
		return V3AAdvanceEvidence{}, err
	}
	return clock.advanceV3Observed(ctx, out, from, until, cells, options)
}

func (r Runner) VerifyV3B() (native.History, error) {
	clock, out, err := r.openV3B()
	if err != nil {
		return native.History{}, err
	}
	return clock.native(out).Verify()
}

func (r Runner) VerifyV3BWithSamples(cells []int) (V3AVerification, error) {
	clock, out, err := r.openV3B()
	if err != nil {
		return V3AVerification{}, err
	}
	return clock.verifyV3WithSamples(out, cells)
}

func (r Runner) RecoverV3B(day int) (model.DayReceipt, error) {
	clock, out, err := r.openV3B()
	if err != nil {
		return model.DayReceipt{}, err
	}
	return clock.native(out).Recover(day)
}
