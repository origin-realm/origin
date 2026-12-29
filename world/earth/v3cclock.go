package earth

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
)

const v3CCloudSourceSHA256 = "3dda721310b65eb6334b33fc125f04eae2cbedbfeb9c38d60787c65b0a0f7df9"

type v3CClock struct {
	core             *v3Clock
	parameterSHA     string
	operators        cloudc.Operators
	audit            func(model.Grid, cloudc.State, cloudc.DayResult) error
	observe          func(cloudc.State, cloudc.DayResult, model.DayReceipt)
	initial, current cloudc.State
	genesis, receipt model.DayReceipt
	priorSHA         string
}

func bindV3CClock(core *v3Clock, p v3CParameters, parameterSHA string, ops cloudc.Operators, audit func(model.Grid, cloudc.State, cloudc.DayResult) error) (*v3CClock, error) {
	if core.genesis.StateSHA256 != p.BPhysicalD0SHA256 {
		return nil, errors.New("earth V3-C: reconstructed B physical D0 does not match the selected B state")
	}
	if ops.RemainingWindows == nil || audit == nil {
		return nil, errors.New("earth V3-C: a bound air window and independent audit are required")
	}
	initial, err := cloudc.NewBirth(core.initial, ops.Identity, ops.Columns, core.genesis.StateSHA256)
	if err != nil {
		return nil, err
	}
	genesis := model.DayReceipt{StateSHA256: hashV3CState(initial), Budget: core.genesis.Budget}
	return &v3CClock{core: core, parameterSHA: parameterSHA, operators: ops, audit: audit,
		initial: initial, current: initial, genesis: genesis, receipt: genesis}, nil
}

func (s *v3CClock) step(previous model.DayReceipt, day int) (model.DayReceipt, error) {
	if day == s.receipt.Day && previous.Day == day-1 && previous.StateSHA256 == s.priorSHA {
		return s.receipt, nil
	}
	if previous.Day == 0 && previous.StateSHA256 == s.genesis.StateSHA256 && s.receipt.Day != 0 {
		s.current, s.receipt, s.priorSHA = s.initial, s.genesis, ""
	}
	if previous.Day != s.receipt.Day || previous.StateSHA256 != s.receipt.StateSHA256 || day != previous.Day+1 {
		return model.DayReceipt{}, fmt.Errorf("earth V3-C: wrong native predecessor for day %d", day)
	}
	s.core.loadDayForcing(day)
	ops := s.operators
	ops.OpeningCut = v3OpeningCut(s.parameterSHA, previous)
	var auditedCoreSHA string
	coreCalls := 0
	ops.CoreStep = func(_ model.Grid, opening v3.State, forcing []model.Forcing, drivers []model.V2Drivers) (v3.DayResult, error) {
		coreCalls++
		if coreCalls != 1 {
			return v3.DayResult{}, errors.New("earth V3-C: core day was requested more than once")
		}
		return s.core.computeCore(ops.OpeningCut, day, opening, forcing, drivers)
	}
	ops.CoreStateSHA = func(state v3.State) (string, error) {
		auditedCoreSHA = hashV3State(state)
		return auditedCoreSHA, nil
	}
	grid := s.core.materials.input.Grid
	result, err := cloudc.ComputeDetailed(grid, s.current, s.core.forcing, s.core.drivers, ops)
	if err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth V3-C: day %d failed before ACK: %w", day, err)
	}
	if coreCalls != 1 || auditedCoreSHA == "" || result.Trace.CoreStateSHA256 != auditedCoreSHA {
		return model.DayReceipt{}, fmt.Errorf("earth V3-C: day %d did not bind its one audited B core", day)
	}
	if err := s.audit(grid, s.current, result); err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth V3-C: day %d audit refused before ACK: %w", day, err)
	}
	receipt := model.DayReceipt{Day: day, StateSHA256: hashV3CState(result.State), Budget: result.Budget}
	if s.observe != nil {
		s.observe(s.current, result, receipt)
	}
	s.current, s.priorSHA, s.receipt = result.State, previous.StateSHA256, receipt
	return s.receipt, nil
}

func (s *v3CClock) native(out string) native.Runner {
	return native.Runner{Out: out, ManifestSHA256: s.core.parameters.Material.InputSHA256,
		Limit: s.core.parameters.LimitDays, Initial: s.genesis, Step: s.step,
		PhysicsV3: &native.PhysicsV3{ParametersSHA256: s.parameterSHA}}
}

func hashV3CState(state cloudc.State) string {
	identity := state.Identity
	digest := sha256.New()
	out := bufio.NewWriter(digest)
	w := v3StateWriter{target: out}
	w.label("ORIGIN-EARTH-CLOUD-STATE/1")
	for _, label := range []string{identity.BPhysicsSHA256, identity.BAtmosphereSHA256, identity.BPhysicalD0SHA256,
		identity.ColumnsSHA256, identity.CloudCodeSHA256, identity.WindowRecipeSHA256,
		identity.CloudRecipeID, identity.FalloutPolicyID, hashV3State(state.Core)} {
		w.label(label)
	}
	w.words(int64(len(state.Clouds)))
	for _, stock := range state.Clouds {
		w.words(stock.LiquidKg, stock.IceKg)
	}
	out.Flush()
	return hex.EncodeToString(digest.Sum(nil))
}
