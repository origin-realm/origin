package earth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/world/earth/checkpoint"
	"github.com/origin-realm/origin/world/earth/heat/profile"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/ocean"
	"github.com/origin-realm/origin/world/earth/water"
)

const v2InputsFile = "physics-v2.json"
const activeV2OperatorRevision = "inm-v2-split-evap-preflight-03"

type v2Inputs struct {
	Parameters v2Parameters `json:"parameters"`
	Routes     v2Routes     `json:"calving_routes"`
}

func (r Runner) NewV2(inputDir, coastDir, supportDir string) (model.DayReceipt, error) {
	out, err := r.resolveOutput()
	if err != nil {
		return model.DayReceipt{}, err
	}
	if r.JointMask == "" || coastDir == "" || supportDir == "" {
		return model.DayReceipt{}, errors.New("earth V2: require the joint mask and both verified calving source directories")
	}
	input, err := ocean.LoadWithMask(inputDir, r.JointMask)
	if err != nil {
		return model.DayReceipt{}, err
	}
	calving, err := water.LoadCalvingRoutes(coastDir, supportDir, input.Grid)
	if err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth V2: verify calving source: %w", err)
	}
	routes := v2Routes{SourceSHA256: calving.SourceSHA256, Land: calving.Land, Shelf: calving.Shelf}
	routeDigest, err := routes.digest()
	if err != nil {
		return model.DayReceipt{}, err
	}
	source := v2Inputs{
		Parameters: v2Parameters{
			OperatorRevision: activeV2OperatorRevision, Climate: profile.PMIP4LGM(), AirDiffusivityM2S: 1_060_000, SeaDiffusivityM2S: 1_000,
			IceDischargeDays: 3_650, SeaIceDensityKgM3: 917, CalvingRoutesSHA256: routeDigest,
		},
		Routes: routes,
	}
	if err := os.Mkdir(out, 0700); err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth V2: create archive: %w", err)
	}
	localInput, localMask := filepath.Join(out, inputDirectory), filepath.Join(out, maskDirectory)
	if err := copyMaterials(inputDir, localInput, ocean.ManifestFile, input.Files); err != nil {
		return model.DayReceipt{}, err
	}
	if err := copyMaterials(r.JointMask, localMask, ocean.JointMaskManifestFile, input.MaskFiles); err != nil {
		return model.DayReceipt{}, err
	}
	local, err := ocean.LoadWithMask(localInput, localMask)
	if err != nil {
		return model.DayReceipt{}, err
	}
	if local.ManifestSHA256 != input.ManifestSHA256 || local.JointMaskSHA256 != input.JointMaskSHA256 {
		return model.DayReceipt{}, errors.New("earth V2: source changed during copying")
	}
	clock, err := source.compile(local)
	if err != nil {
		return model.DayReceipt{}, err
	}
	encoded, err := json.Marshal(source)
	if err != nil {
		return model.DayReceipt{}, err
	}
	if err := os.WriteFile(filepath.Join(out, v2InputsFile), encoded, 0600); err != nil {
		return model.DayReceipt{}, err
	}
	if err := clock.native(out).New(); err != nil {
		return model.DayReceipt{}, err
	}
	_, err = checkpoint.WriteV2(filepath.Join(out, checkpointDirectory), 0, clock.cacheSHA, clock.initial)
	return clock.genesis, err
}

func (source v2Inputs) compile(input *ocean.Inputs) (*v2Clock, error) {
	options, err := bindV2(input.Grid, source.Parameters, source.Routes)
	if err != nil {
		return nil, err
	}
	return newV2Clock(input, source.Parameters, options)
}

func (r Runner) openV2() (*v2Clock, string, error) {
	out, err := r.resolveOutput()
	if err != nil {
		return nil, "", err
	}
	if r.JointMask != "" {
		return nil, "", errors.New("earth V2: can't replace a joint-mask source during reopening")
	}
	encoded, err := os.ReadFile(filepath.Join(out, v2InputsFile))
	if err != nil {
		return nil, "", err
	}
	var source v2Inputs
	if err := json.Unmarshal(encoded, &source); err != nil {
		return nil, "", err
	}
	canonical, err := json.Marshal(source)
	if err != nil || !bytes.Equal(encoded, canonical) {
		return nil, "", errors.New("earth V2: archived physics/source selection is not in canonical form")
	}
	input, err := ocean.LoadWithMask(filepath.Join(out, inputDirectory), filepath.Join(out, maskDirectory))
	if err != nil {
		return nil, "", err
	}
	clock, err := source.compile(input)
	return clock, out, err
}

// AdvanceV2 is explicit: regular Advance remains built against the V1
// profile, and there is no conversion of previously recorded archives.
func (r Runner) AdvanceV2(ctx context.Context, from, until int) (model.DayReceipt, error) {
	clock, out, err := r.openV2()
	if err != nil {
		return model.DayReceipt{}, err
	}
	return clock.advance(ctx, out, from, until, v2Observers{})
}

func (r Runner) VerifyV2() (native.History, error) {
	clock, out, err := r.openV2()
	if err != nil {
		return native.History{}, err
	}
	return clock.native(out).Verify()
}

func (r Runner) RecoverV2(day int) (model.DayReceipt, error) {
	clock, out, err := r.openV2()
	if err != nil {
		return model.DayReceipt{}, err
	}
	receipt, err := clock.native(out).Recover(day)
	if err != nil {
		return receipt, err
	}
	digest, err := checkpoint.WriteV2(filepath.Join(out, checkpointDirectory), receipt.Day, clock.cacheSHA, clock.current)
	if err != nil {
		return receipt, fmt.Errorf("earth V2: day %d is committed; checkpoint failed: %w", receipt.Day, err)
	}
	if digest != receipt.StateSHA256 {
		return receipt, errors.New("earth V2: recovered checkpoint differs from the native receipt")
	}
	return receipt, nil
}
