package earth

import (
	"context"
	"fmt"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
)

func (s *v3FalloutClock) advance(ctx context.Context, out string, from, until int, filmPath string,
	report func(V3CWaterPublication), reportLimits func(V3FalloutLimitsDay, error)) (model.DayReceipt, error) {
	if filmPath == "" && reportLimits == nil {
		return s.native(out).Pace(ctx, from, until, time.Nanosecond, native.PaceHooks{})
	}
	m := s.core.materials
	revision, profile := v3FalloutRevision, "v3-c-fallout"
	if s.stable != nil {
		revision, profile = s.stable.profile.OperatorRevision, "v3-c-stable"
	}
	var film *v3CFilmPublisher
	if filmPath != "" {
		if report == nil {
			return model.DayReceipt{}, fmt.Errorf("earth V3 fallout: a film publication reporter is required")
		}
		layout, err := newV3CFilmLayout(m.input.Grid, m.ice.Supports, m.topology.Nodes())
		if err != nil {
			return model.DayReceipt{}, err
		}
		film = &v3CFilmPublisher{layout: layout}
	}
	var pending v3CFilmCapture
	var limits V3FalloutLimitsDay
	var limitErr error
	var feed *v3StableFeed
	var restore *native.ReplayDiagnostics
	var prepare func(model.DayReceipt, int) error
	if s.stable != nil {
		feed = &v3StableFeed{s: s, until: until}
		if from > 0 {
			restore = feed.restore(ctx)
		}
		// Only compute the deterministic candidate here. The native law
		// reuses s.step's checked cache; the world and observation window
		// move only on the eventual ACK. A crash during the long calculation
		// now leaves a closed prefix rather than a held STARTED day.
		prepare = func(prev model.DayReceipt, day int) error {
			if !v3StableSameReceipt(prev, s.receipt) {
				return fmt.Errorf("stable preflight: D%d has the wrong full predecessor", day)
			}
			_, err := s.step(prev, day)
			return err
		}
	}
	capture := func(result cloudfallout.DayResult, receipt model.DayReceipt) {
		pending = v3CFilmCapture{day: receipt.Day, stateSHA: receipt.StateSHA256}
		if len(result.Trace.FinalTemperature) != len(film.layout.support) {
			pending.err = fmt.Errorf("earth V3 fallout: final post-cloud temperature shape differs")
			return
		}
		pending.cells, pending.err = film.layout.valuesForCore(result.State.Core, result.Trace.Core.Prepared.Surface,
			func(i int) (int32, error) { return result.Trace.FinalTemperature[i].AirMK, nil })
	}
	// Only the necessary and verified open may provide a missing tail frame.
	// No frame failure sends a day again or pretends the native ACK went away.
	s.observe = func(result cloudfallout.DayResult, receipt model.DayReceipt) {
		if restore != nil {
			feed.stage(result, receipt)
		}
		if film != nil && receipt.Day == from {
			capture(result, receipt)
		}
	}
	defer func() { s.observe = nil }()
	r, err := s.native(out).Pace(ctx, from, until, time.Nanosecond, native.PaceHooks{
		Restore: restore,
		Prepare: prepare,
		Opened: func(history native.History) error {
			if feed != nil {
				if from == 0 {
					if err := feed.open(history); err != nil {
						return err
					}
				} else if err := feed.window.observer.Seal(history); err != nil {
					return fmt.Errorf("earth stable: prefix not identical; D%d has not been advanced: %w", from, err)
				}
			}
			if film != nil {
				film.openVerified(out, filmPath, history, m.input.Grid, m.identity.InputSHA256, s.parameterSHA,
					revision, profile, s.genesis.StateSHA256, s.initial.Core, s.binding.Base.Columns, pending, report)
				if s.stable != nil && film.writer == nil {
					return fmt.Errorf("earth V3 stable: D%d native head is intact; daily film could not be opened without a gap", len(history.Days))
				}
			}
			pending = v3CFilmCapture{}
			worldHash, runID := string(history.WorldHash), string(history.RunID)
			s.observe = func(result cloudfallout.DayResult, receipt model.DayReceipt) {
				if film != nil && film.writer != nil {
					capture(result, receipt)
				}
				if feed != nil {
					feed.stage(result, receipt)
					return
				}
				if reportLimits != nil {
					limits, limitErr = captureV3FalloutLimits(m.input.Grid, result, receipt)
					if limitErr == nil {
						weather, err := captureV3FalloutWeather(m.input.Grid, s.current, result, receipt.Day)
						limits.Weather = weather
						if err != nil {
							limits.WeatherUnavailable = err.Error()
						}
					}
					limits.WorldHash, limits.RunID, limits.InputSHA, limits.PhysicsSHA = worldHash, runID, m.identity.InputSHA256, s.parameterSHA
				}
			}
			return nil
		},
		Committed: func(receipt model.DayReceipt, anchor chronos.PrefixAnchor) error {
			if film != nil && film.writer != nil {
				film.appendConfirmed(v3CFilmAck(receipt, anchor), pending, report)
				pending = v3CFilmCapture{}
			}
			var stableErr error
			if feed != nil {
				committed, err := feed.commit(receipt, anchor, true)
				stableErr = err
				reportLimits(committed, err)
			} else if reportLimits != nil {
				if limitErr == nil && (limits.Day != receipt.Day || limits.StateSHA256 != receipt.StateSHA256) {
					limitErr = fmt.Errorf("earth V3 fallout: no limits projection of the committed native day")
				}
				limits.Day, limits.StateSHA256, limits.Anchor = receipt.Day, receipt.StateSHA256, anchor
				reportLimits(limits, limitErr)
				limits, limitErr = V3FalloutLimitsDay{}, nil
			}
			if s.stable != nil && film != nil && film.writer == nil {
				return fmt.Errorf("earth V3 stable: D%d is already acknowledged at position %d; daily film needs the corresponding receipt, not a new physical day", receipt.Day, anchor.Position)
			}
			if stableErr != nil {
				return fmt.Errorf("earth V3 stable: D%d already acknowledged at position %d; observation failed: %w", receipt.Day, anchor.Position, stableErr)
			}
			return nil
		},
	})
	if film != nil {
		if closeErr := film.close(); closeErr != nil {
			report(V3CWaterPublication{Day: r.Day, Film: true, Path: film.path, Err: closeErr})
		}
	}
	return r, err
}
