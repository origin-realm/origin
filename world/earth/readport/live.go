package readport

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/origin-realm/origin/world/earth"
)

// Reader updates come only from the native session notification after a
// settled day. HTTP connections never participate in the owner's clock.
func pacing(runner earth.Runner, rate float64, until int, interval time.Duration) func(context.Context, *catalog, func(error)) <-chan error {
	return func(ctx context.Context, c *catalog, _ func(error)) <-chan error {
		done := make(chan error, 1)
		go func() { done <- runPaced(ctx, c, runner, rate, until, interval) }()
		return done
	}
}

func runPaced(ctx context.Context, c *catalog, runner earth.Runner, rate float64, until int, interval time.Duration) error {
	session, err := runner.OpenReadSession()
	if err != nil {
		return err
	}
	first := nativeSnapshot(session)
	if until > 0 && first.HeadDay >= until {
		return fmt.Errorf("-until must be after committed day %d", first.HeadDay)
	}
	c.setPace(rate)
	if err := c.publish(first); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	writer := make(chan error, 1)
	go func() {
		_, err := runner.Pace(ctx, first.HeadDay, until, interval, session)
		writer <- err
	}()
	for {
		nextCommit := session.ReadUpdates()
		if err := c.publish(nativeSnapshot(session)); err != nil {
			cancel()
			return errors.Join(err, normalizeStop(<-writer))
		}
		select {
		case <-nextCommit:
		case err := <-writer:
			return errors.Join(c.publish(nativeSnapshot(session)), normalizeStop(err))
		}
	}
}

func normalizeStop(err error) error {
	if err == earth.ErrPaceStopped || err == context.Canceled {
		return nil
	}
	if combined, ok := err.(interface{ Unwrap() []error }); ok {
		var failures []error
		for _, cause := range combined.Unwrap() {
			failures = append(failures, normalizeStop(cause))
		}
		return errors.Join(failures...)
	}
	return err
}
