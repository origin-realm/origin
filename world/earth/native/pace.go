package native

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/world/earth/model"
)

// ErrPaceStopped means the operator's STOP file was present before a new day.
// Pace never removes that file and never interrupts a started native day.
var ErrPaceStopped = errors.New("earth: pace stopped by STOP file")

// Only Opened and Committed receive authoritative cuts. Restore is private
// until Opened, and Prepare may compute a pure candidate but never publish it.
// The latter keeps long computation outside an unretryable STARTED attempt.
type PaceHooks struct {
	Restore   *ReplayDiagnostics
	Prepare   func(previous model.DayReceipt, day int) error
	Opened    func(History) error
	Committed func(model.DayReceipt, chronos.PrefixAnchor) error
}

func ownedReceipt(receipt model.DayReceipt) model.DayReceipt {
	receipt.Budget.Process = maps.Clone(receipt.Budget.Process)
	return receipt
}

func ownedHistory(history History) History {
	owned := history
	owned.Initial = ownedReceipt(history.Initial)
	owned.Days = slices.Clone(history.Days)
	for i := range owned.Days {
		owned.Days[i] = ownedReceipt(history.Days[i])
	}
	owned.Cuts = slices.Clone(history.Cuts)
	return owned
}

// Pace holds one managed writer until the requested bound, a stop, or failure.
// The first day starts immediately; interval is a host delay after each ACK,
// not elapsed world time. Context cancellation is observed between whole days.
func (r Runner) Pace(ctx context.Context, from, until int, interval time.Duration, hooks PaceHooks) (receipt model.DayReceipt, err error) {
	if ctx == nil || interval <= 0 || from < 0 || until <= from || until > r.Limit {
		return receipt, errors.New("earth native: pace requires context, positive interval and a valid day interval")
	}
	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	var replay *diagnosticReplay
	if hooks.Restore != nil {
		replay, err = r.attachDiagnostics(*hooks.Restore, from)
		if err != nil {
			return receipt, err
		}
	}
	w, err := r.load()
	if err != nil {
		return receipt, err
	}
	run, err := kernel.OpenManagedRun(w.config)
	if err != nil {
		return receipt, err
	}
	defer func() { err = errors.Join(err, run.Close()) }()
	next, err := run.NextMoment()
	if err != nil {
		return receipt, err
	}
	if int(next) != from {
		return receipt, fmt.Errorf("earth native: expected next moment %d, confirmed %d", from, next)
	}
	history, err := r.project(run.State(), run.ReadAcknowledgedHistoryPage, run.AcknowledgedPrefixAnchor)
	if err != nil {
		return receipt, err
	}
	history.AionID = string(w.config.Realm.Realm().Identity.AionID)
	history.WorldHash = w.config.Realm.ContentHash()
	history.RunID = w.config.Run
	if replay != nil {
		if err := replay.confirm(history); err != nil {
			return receipt, err
		}
	}
	receipt = history.last()
	if hooks.Opened != nil {
		if err := hooks.Opened(ownedHistory(history)); err != nil {
			return receipt, err
		}
	}
	lastEvent := history.lastEvent
	onSettled := r.OnSettled
	var anchor chronos.PrefixAnchor
	r.OnSettled = func(owned model.DayReceipt) error {
		if hooks.Committed != nil {
			if err := hooks.Committed(owned, anchor); err != nil {
				return err
			}
		}
		if onSettled != nil {
			return onSettled(owned)
		}
		return nil
	}
	for day := from + 1; day <= until; day++ {
		if err := paceBoundary(ctx, r.Out); err != nil {
			return receipt, err
		}
		if day > from+1 {
			if err := waitPace(ctx, r.Out, interval); err != nil {
				return receipt, err
			}
		}
		if err := paceBoundary(ctx, r.Out); err != nil {
			return receipt, err
		}
		if hooks.Prepare != nil {
			if err := hooks.Prepare(ownedReceipt(receipt), day); err != nil {
				return receipt, fmt.Errorf("earth native: D%d preflight failed before OPEN; last confirmed D%d: %w", day, receipt.Day, err)
			}
			if err := paceBoundary(ctx, r.Out); err != nil {
				return receipt, err
			}
		}
		frozen, err := run.Freeze(spec.WorldMoment(day-1), nil)
		if err != nil {
			return receipt, err
		}
		if _, err := run.Drive(frozen.ID); err != nil {
			return receipt, err
		}
		cut, err := run.Settle(frozen.ID)
		if err != nil {
			return receipt, err
		}
		anchor = cut.Anchor
		receipt, lastEvent, err = settledAfter(run.ReadAcknowledgedHistoryPage, lastEvent, day)
		if err != nil {
			return receipt, err
		}
		if err := r.notify(receipt, *w.computed); err != nil {
			return receipt, err
		}
	}
	return receipt, nil
}

func waitPace(ctx context.Context, out string, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	stopCheck := time.NewTicker(time.Second)
	defer stopCheck.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return paceBoundary(ctx, out)
		case <-stopCheck.C:
			if err := paceBoundary(ctx, out); err != nil {
				return err
			}
		}
	}
}

func paceBoundary(ctx context.Context, out string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(out, "STOP")); err == nil {
		return ErrPaceStopped
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("earth native: inspect STOP file: %w", err)
	}
	return nil
}
