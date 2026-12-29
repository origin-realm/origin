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

const v3AInputsFile = "physics-v3-a.json"

func (r Runner) NewV3A(source V3MaterialDirs) (model.DayReceipt, error) {
	return r.newV3A(source, false)
}

// NewV3AWithWholeM2 creates a new, explicitly audited identity. It cannot
// extend or rewrite a historical A archive.
func (r Runner) NewV3AWithWholeM2(source V3MaterialDirs) (model.DayReceipt, error) {
	return r.newV3A(source, true)
}

func (r Runner) newV3A(source V3MaterialDirs, wholeM2 bool) (model.DayReceipt, error) {
	out, err := r.resolveOutput()
	if err != nil {
		return model.DayReceipt{}, err
	}
	original, err := loadV3Materials(source)
	if err != nil {
		return model.DayReceipt{}, err
	}
	pinned := v3AProfile(original.identity)
	if wholeM2 {
		pinned = v3AWholeIceAuditProfile(original.identity)
	}
	input := original.input
	original = v3Materials{} // Do not retain both reconstructed terrain graphs.
	if err := os.Mkdir(out, 0700); err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth V3-A: create fresh archive: %w", err)
	}
	archive := v3ArchiveDirs(out)
	if err := copyV3Materials(source, archive, input); err != nil {
		return model.DayReceipt{}, err
	}
	local, err := loadV3Materials(archive)
	if err != nil {
		return model.DayReceipt{}, err
	}
	if local.identity != pinned.Material {
		return model.DayReceipt{}, errors.New("earth V3-A: a source changed while it was copied")
	}
	encoded, err := json.Marshal(pinned)
	if err != nil {
		return model.DayReceipt{}, err
	}
	clock, err := compileV3A(local, pinned, v2Digest(encoded))
	if err != nil {
		return model.DayReceipt{}, err
	}
	if err := os.WriteFile(filepath.Join(out, v3AInputsFile), encoded, 0600); err != nil {
		return model.DayReceipt{}, err
	}
	if err := clock.native(out).New(); err != nil {
		return model.DayReceipt{}, err
	}
	return clock.genesis, nil
}

func (r Runner) openV3A() (*v3Clock, string, error) {
	out, err := r.resolveOutput()
	if err != nil {
		return nil, "", err
	}
	if r.JointMask != "" {
		return nil, "", errors.New("earth V3-A: reopening cannot replace pinned source material")
	}
	raw, err := os.ReadFile(filepath.Join(out, v3AInputsFile))
	if err != nil {
		return nil, "", err
	}
	var pinned v3AParameters
	if err := json.Unmarshal(raw, &pinned); err != nil {
		return nil, "", err
	}
	canonical, err := json.Marshal(pinned)
	if err != nil || !bytes.Equal(canonical, raw) {
		return nil, "", errors.New("earth V3-A: archived parameter file is not canonical")
	}
	materials, err := loadV3Materials(v3ArchiveDirs(out))
	if err != nil {
		return nil, "", err
	}
	if !validV3AProfile(pinned, materials.identity) {
		return nil, "", errors.New("earth V3-A: archived profile or physical source does not match the selected law")
	}
	clock, err := compileV3A(materials, pinned, v2Digest(raw))
	return clock, out, err
}

func (r Runner) AdvanceV3A(ctx context.Context, from, until int) (model.DayReceipt, error) {
	clock, out, err := r.openV3A()
	if err != nil {
		return model.DayReceipt{}, err
	}
	return clock.advance(ctx, out, from, until)
}

func (r Runner) VerifyV3A() (native.History, error) {
	clock, out, err := r.openV3A()
	if err != nil {
		return native.History{}, err
	}
	return clock.native(out).Verify()
}

func (r Runner) RecoverV3A(day int) (model.DayReceipt, error) {
	clock, out, err := r.openV3A()
	if err != nil {
		return model.DayReceipt{}, err
	}
	return clock.native(out).Recover(day)
}
