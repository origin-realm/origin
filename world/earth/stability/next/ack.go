package nextgate

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/model"
)

// PendingACK bridges a Step callback that runs BEFORE native ACK. Stage is
// provisional only; it does not increment diagnostic days or monthly sums.
// The host retains immutable typed actual states/trace for CheckActual until
// Commit sees the real native result, then drops that one pending frame.
type PendingACK struct {
	Observer *Observer
	pending  *Day
}

func (p *PendingACK) Stage(candidate Day) error {
	if p.Observer == nil || p.pending != nil {
		return fmt.Errorf("next gate: missing observer or prior candidate still awaits its real native ACK")
	}
	if candidate.Receipt.Day != p.Observer.day+1 {
		return fmt.Errorf("next gate: provisional computation is not the next native day")
	}
	candidate.Before = cloneView(candidate.Before)
	candidate.After = cloneView(candidate.After)
	candidate.Receipt = copyReceipt(candidate.Receipt)
	candidate.Audit.Process = mapCloneStrings(candidate.Audit.Process)
	candidate.Process = cloneProcesses(candidate.Process)
	candidate.Limits = cloneLimitDay(candidate.Limits)
	probes := make([]ProbeSample, len(candidate.Probes))
	for i, sample := range candidate.Probes {
		fields := map[string]ProbeValue{}
		for id, v := range sample.Fields {
			fields[id] = v
		}
		probes[i] = ProbeSample{Cell: sample.Cell, Fields: fields}
	}
	candidate.Probes = probes
	p.pending = &candidate
	return nil
}

func (p *PendingACK) Commit(actual model.DayReceipt, anchor chronos.PrefixAnchor) error {
	if p.pending == nil {
		return fmt.Errorf("next gate: ACK has no staged same-day physical result")
	}
	if anchor.Position == 0 || receiptHash(actual) != receiptHash(p.pending.Receipt) {
		return fmt.Errorf("next gate: actual native ACK differs from candidate; inspect already-landed native anchor, do not rerun Step")
	}
	day := *p.pending
	day.Receipt = copyReceipt(actual)
	day.Anchor = anchor
	if day.Limits != nil && day.Limits.Anchor.Position == 0 {
		day.Limits.Anchor = anchor
	}
	if err := p.Observer.Observe(day); err != nil {
		return err
	}
	p.pending = nil
	return nil
}

func mapCloneStrings(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	r := make(map[string]string, len(m))
	for k, v := range m {
		r[k] = v
	}
	return r
}
func cloneProcesses(p *ProcessDay) *ProcessDay {
	if p == nil {
		return nil
	}
	copy := *p
	for i := 0; i < 3; i++ {
		copy.ClimateRequested[i] = append([]int64(nil), p.ClimateRequested[i]...)
		copy.ClimatePaid[i] = append([]int64(nil), p.ClimatePaid[i]...)
	}
	copy.ExtraCloudRain = append([]int64(nil), p.ExtraCloudRain...)
	copy.ExtraCloudSnow = append([]int64(nil), p.ExtraCloudSnow...)
	copy.CloudRainCredit = append([]int64(nil), p.CloudRainCredit...)
	copy.CloudSnowCredit = append([]int64(nil), p.CloudSnowCredit...)
	copy.Assimilation = append([]int64(nil), p.Assimilation...)
	copy.AutotrophicRespiration = append([]int64(nil), p.AutotrophicRespiration...)
	copy.DetritusRespiration = append([]int64(nil), p.DetritusRespiration...)
	copy.Turnover = append([]int64(nil), p.Turnover...)
	copy.Occurred = make(map[string]bool, len(p.Occurred))
	for id, v := range p.Occurred {
		copy.Occurred[id] = v
	}
	copy.IcePieces = append([]IcePiece(nil), p.IcePieces...)
	copy.TropicalCoverKnown = append([]bool(nil), p.TropicalCoverKnown...)
	copy.TropicalCoveredM2 = make([]*big.Rat, len(p.TropicalCoveredM2))
	for i, v := range p.TropicalCoveredM2 {
		if v != nil {
			copy.TropicalCoveredM2[i] = new(big.Rat).Set(v)
		}
	}
	return &copy
}
