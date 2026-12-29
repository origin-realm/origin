package main

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const separateWaitInterval = time.Second

func parseSeparateDuration(raw string) (time.Duration, error) {
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 || d > time.Hour {
		return 0, errors.New("The wait duration must be greater than zero and no more than 1h, for example 5m")
	}
	return d, nil
}

func separateWaitContextErr(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// The deadline may have passed before the context timer has delivered
	// Done. Never start an inspection or call success in that window.
	if until, ok := ctx.Deadline(); ok && !time.Now().Before(until) {
		return context.DeadlineExceeded
	}
	return nil
}

func waitSeparateChange(ctx context.Context, interval time.Duration, inspect func() (bool, error)) (bool, error) {
	for {
		if err := separateWaitContextErr(ctx); err != nil {
			return false, err
		}
		changed, err := inspect()
		if stop := separateWaitContextErr(ctx); stop != nil {
			return false, stop
		}
		if changed || err != nil {
			return changed, err
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(interval):
		}
	}
}

// Only a foreground operation with its original deadline can wait on a gate.
type separateGateWindow struct{ context.Context }

type separateInboxStamp struct {
	gateBusy    bool
	gateFailed  bool
	fingerprint string
	answerPage  string
	offerPage   string
}

func readSeparateInbox(dir, offerPage string) (separateInboxStamp, separateAnswer, bool) {
	stamp := separateInboxStamp{offerPage: offerPage}
	// A writer with the gate is not a malformed or rejected answer.
	release, gateErr := lockSeparateGate(nil, dir, false)
	if gateErr != nil {
		stamp.gateBusy = separateGateBusy(gateErr)
		stamp.gateFailed = !stamp.gateBusy
		return stamp, separateAnswer{}, false
	}
	raw, err := readSeparateFile(dir, separateAnswerName, entry.LocalReplyLimit)
	if release != nil {
		release()
	}
	if errors.Is(err, os.ErrNotExist) {
		return stamp, separateAnswer{}, false
	}
	if err != nil {
		stamp.fingerprint = "unreadable"
		return stamp, separateAnswer{}, false
	}
	stamp.fingerprint = separateFingerprint(raw)
	answer, err := parseSeparateAnswer(raw)
	stamp.answerPage = answer.page
	return stamp, answer, err == nil
}

func runSeparateForeground(ctx context.Context, cfg separateConfig, seats []string, state *separateState, sweep func(context.Context, map[string]separateInboxStamp) (bool, error)) error {
	done, err := sweep(ctx, nil)
	for !done && err == nil {
		stable, waitErr := waitSeparateInbox(ctx, cfg, seats, state.Tickets, separateWaitInterval)
		if waitErr != nil {
			return waitErr
		}
		if err := separateWaitContextErr(ctx); err != nil {
			return err
		}
		done, err = sweep(ctx, stable)
	}
	return err
}

func waitSeparateInbox(ctx context.Context, cfg separateConfig, seats []string, tickets map[string]separateTicket, interval time.Duration) (map[string]separateInboxStamp, error) {
	var previous, stable map[string]separateInboxStamp
	_, err := waitSeparateChange(ctx, interval, func() (bool, error) {
		current := make(map[string]separateInboxStamp)
		stable = make(map[string]separateInboxStamp)
		for _, key := range seats {
			ticket := tickets[key]
			stamp, _, _ := readSeparateInbox(cfg.Seats[key], ticket.Page)
			if stamp.gateBusy {
				continue
			} // Not observed; do not consume or reject.
			if stamp.gateFailed {
				return false, errors.New("Could not verify this seat's transfer gate")
			}
			if stamp.fingerprint == "" || stamp.fingerprint == ticket.Seen {
				continue
			}
			current[key] = stamp
			if stamp == previous[key] {
				stable[key] = stamp
			}
		}
		previous = current
		return len(stable) > 0, nil
	})
	return stable, err
}
