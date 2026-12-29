package drymass

import (
	"math/big"
	"slices"
)

// ForkCommitted makes an independent ledger at this closed step boundary.
// It reads only an existing ledger, not caller-supplied checkpoint state.
// As with Step, the source must not be in concurrent use.
func (l *Ledger) ForkCommitted() *Ledger {
	fork := &Ledger{
		nx:      l.nx,
		columns: l.columns,
		area:    slices.Clone(l.area),
		stocks:  slices.Clone(l.stocks),
		next:    make([]int64, len(l.stocks)),
		faces:   slices.Clone(l.faces),
		wStart:  l.wStart,
		total:   l.total,
		checks:  l.checks,
	}
	if l.vapor == nil {
		return fork
	}

	// A new step fills its staging buffers before use. Keep the committed
	// fraction representation exactly, but give each big.Int its own words.
	vapor := l.vapor
	cells := len(vapor.kg)
	fork.vapor = &vaporLedger{
		kg:         slices.Clone(vapor.kg),
		next:       make([]int64, cells),
		carry:      make([]vaporFraction, cells),
		nextCarry:  make([]vaporFraction, cells),
		paymentDen: make([]big.Int, cells),
		remaining:  make([]int64, cells),
		transfers:  make([]int64, len(l.faces)),
	}
	for i := range vapor.carry {
		fork.vapor.carry[i].numerator.Set(&vapor.carry[i].numerator)
		fork.vapor.carry[i].denominator.Set(&vapor.carry[i].denominator)
	}
	return fork
}
