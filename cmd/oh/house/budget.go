package house

import (
	"errors"
	"flag"
	"fmt"
	"path/filepath"

	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
)

func validateBudgetFlags(f *flag.FlagSet) error {
	var count int
	var invalid error
	f.Visit(func(option *flag.Flag) {
		switch option.Name {
		case "budget", "change-budget":
			count++
			if _, err := seatbudget.ParseUSD(option.Value.String()); err != nil {
				invalid = fmt.Errorf("--%s: %w", option.Name, err)
			}
		}
	})
	if count > 1 {
		return errors.New("--budget and --change-budget are mutually exclusive")
	}
	return invalid
}

func (h *host) initialBudget() (string, error) {
	if h.changeLimit != "" {
		return "", errors.New("use --budget, not --change-budget, for a new volume")
	}
	if h.limit != "" {
		return h.limit, nil
	}
	if h.real {
		return "", errors.New("set --budget explicitly when opening a live volume")
	}
	return "2.00", nil
}

// budgetLimit keeps the lowest legacy limit: older hosts could record an initial budget again
// on an ordinary restart. Only an explicit budget change establishes an intentional change.
func (h *host) budgetLimit() (limit string, recorded bool, err error) {
	limit = h.config.InitialLimit
	var nanos int64
	if limit != "" {
		nanos, err = seatbudget.ParseUSD(limit)
		if err != nil {
			return "", false, fmt.Errorf("invalid cap in the volume header: %w", err)
		}
	}
	for _, row := range h.log.rows {
		if row.Kind != "budget-opened" && row.Kind != "budget-changed" {
			continue
		}
		value, err := seatbudget.ParseUSD(row.Reason)
		if err != nil {
			return "", false, fmt.Errorf("invalid cap at resident ledger line %d: %w", row.Line, err)
		}
		if limit == "" || row.Kind == "budget-changed" || value < nanos {
			limit, nanos = row.Reason, value
		}
		recorded = true
	}
	return limit, recorded, nil
}

func (h *host) openBudget() error {
	limit, recorded, err := h.budgetLimit()
	if err != nil {
		return err
	}
	var kind string
	switch {
	case h.changeLimit != "":
		if limit == "" {
			return errors.New("this volume has no recorded cap; establish its cap with --budget first")
		}
		limit, kind = h.changeLimit, "budget-changed"
	case limit == "":
		if h.limit == "" {
			return errors.New("this volume has no recorded cap; set --budget explicitly")
		}
		limit, kind = h.limit, "budget-opened"
	default:
		if h.limit != "" {
			previous, _ := seatbudget.ParseUSD(limit)
			requested, _ := seatbudget.ParseUSD(h.limit)
			if previous != requested {
				return fmt.Errorf("this volume is capped at $%s; use --change-budget to change it", limit)
			}
		}
		if !recorded {
			kind = "budget-opened"
		}
	}
	h.meter, err = seatbudget.OpenMeter(filepath.Join(h.dir, "budget"), limit)
	if err != nil || kind == "" {
		return err
	}
	return h.log.add(event{Kind: kind, Who: "command", Model: h.model(), Reason: limit})
}
