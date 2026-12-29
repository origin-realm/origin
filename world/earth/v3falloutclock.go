package earth

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
)

type v3FalloutClock struct {
	core             *v3Clock
	parameterSHA     string
	binding          cloudfallout.FullBinding
	audit            cloudfallout.AuditFull
	stable           *v3FalloutStable // nil for the frozen P-limited contrast
	observe          func(cloudfallout.DayResult, model.DayReceipt)
	initial, current cloudfallout.State
	genesis, receipt model.DayReceipt
	priorSHA         string
	restoredAt       int // zero for cold clocks; positive cuts may never rewind
}

func newV3FalloutClock(core *v3Clock, params v3FalloutParameters, parameterSHA string, binding cloudfallout.FullBinding,
	identity cloudfallout.Identity, audit cloudfallout.AuditFull) (*v3FalloutClock, error) {
	if audit == nil || core.physical == nil {
		return nil, errors.New("earth V3 fallout: real source dynamics and an independent full-day audit are required")
	}
	if core.genesis.StateSHA256 != params.BPhysicalD0SHA256 {
		return nil, errors.New("earth V3 fallout: reconstructed physical birth differs from the chosen B D0")
	}
	initial, err := cloudfallout.NewFullBirth(core.initial, identity, binding, core.genesis.StateSHA256)
	if err != nil {
		return nil, err
	}
	stateSHA, err := hashV3FalloutState(initial)
	if err != nil {
		return nil, err
	}
	genesis := model.DayReceipt{StateSHA256: stateSHA, Budget: core.genesis.Budget}
	return &v3FalloutClock{core: core, parameterSHA: parameterSHA, binding: binding, audit: audit,
		initial: initial, current: initial, genesis: genesis, receipt: genesis}, nil
}

func (s *v3FalloutClock) step(previous model.DayReceipt, day int) (model.DayReceipt, error) {
	if s.restoredAt != 0 && day <= s.restoredAt {
		return model.DayReceipt{}, fmt.Errorf("earth clock: restored D%d cannot execute historical physics D%d", s.restoredAt, day)
	}
	if day == s.receipt.Day && previous.Day == day-1 && previous.StateSHA256 == s.priorSHA {
		return s.receipt, nil
	}
	if s.restoredAt == 0 && previous.Day == 0 && previous.StateSHA256 == s.genesis.StateSHA256 && s.receipt.Day != 0 {
		s.current, s.receipt, s.priorSHA = s.initial, s.genesis, ""
	}
	if previous.Day != s.receipt.Day || previous.StateSHA256 != s.receipt.StateSHA256 || day != previous.Day+1 {
		return model.DayReceipt{}, fmt.Errorf("earth V3 fallout: D%d has the wrong verified predecessor", day)
	}
	s.core.loadDayForcing(day)
	cut := v3OpeningCut(s.parameterSHA, previous)
	grid := s.core.materials.input.Grid
	var started time.Time
	if s.stable != nil {
		started = time.Now()
	}
	result, err := cloudfallout.ComputeFull(grid, s.current, s.core.forcing, s.core.drivers, cut,
		s.core.physical, s.binding, hashV3State, s.audit)
	if err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth V3 fallout: D%d failed before ACK: %w", day, err)
	}
	if result.State.Core.Day != int64(day) || result.State.Identity != s.current.Identity || result.Trace.OpeningCut != cut {
		return model.DayReceipt{}, fmt.Errorf("earth V3 fallout: D%d result belongs to a different candidate", day)
	}
	if s.stable != nil {
		if err := checkV3StablePhysicalDay(day, result, s.binding.WetSupports); err != nil {
			return model.DayReceipt{}, err
		}
		s.stable.candidateMicros = time.Since(started).Microseconds()
		if s.stable.profile.recordsPressureIterations() {
			result.Budget.Process["wet.pressure_iterations"] = strconv.Itoa(result.Trace.Receivers.FinalWet.PressureIterations)
		}
	}
	stateSHA, err := hashV3FalloutState(result.State)
	if err != nil {
		return model.DayReceipt{}, err
	}
	receipt := model.DayReceipt{Day: day, StateSHA256: stateSHA, Budget: result.Budget}
	if s.stable != nil && s.stable.lgm != nil {
		if receipt.Budget.Water.Opening != previous.Budget.Water.Closing || receipt.Budget.Heat.Opening != previous.Budget.Heat.Closing {
			return model.DayReceipt{}, fmt.Errorf("earth LGM: D%d audited inventory does not carry the previous dynamic closing balance", day)
		}
		if err := s.stable.lgm.annotate(&receipt.Budget); err != nil {
			return model.DayReceipt{}, err
		}
	}
	if day == 1 && s.stable != nil && s.stable.profile.drainage() {
		if err := s.bindV3StableCO2Receipt(result, receipt); err != nil {
			return model.DayReceipt{}, err
		}
	}
	if s.stable != nil && s.stable.delivery != nil {
		proof, err := s.stable.delivery.day(s.current.Core, result.State.Core, result.Trace.Core, previous, receipt)
		if err != nil {
			return model.DayReceipt{}, err
		}
		digest, err := proof.digest()
		if err != nil {
			return model.DayReceipt{}, err
		}
		receipt.Budget.Process[v3DeliveryNativeKey] = digest
		s.stable.deliveryDay = proof
	}
	if s.observe != nil {
		s.observe(result, receipt)
	}
	s.current, s.priorSHA, s.receipt = result.State, previous.StateSHA256, receipt
	return s.receipt, nil
}

func (s *v3FalloutClock) native(out string) native.Runner {
	return native.Runner{Out: out, ManifestSHA256: s.core.parameters.Material.InputSHA256,
		Limit: s.core.parameters.LimitDays, Initial: s.genesis, Step: s.step,
		PhysicsV3: &native.PhysicsV3{ParametersSHA256: s.parameterSHA}}
}
