package earth

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
)

// ErrPaceStopped identifies a pre-day operator STOP file, not a failed world.
var ErrPaceStopped = native.ErrPaceStopped

// Pace advances one native writer at host intervals. It does not start a
// daemon, catch up to wall time, or alter the world's daily clock. A session,
// when supplied, must describe this exact archive and complete opening cut.
// A zero until selects the engine's own declared final day.
func (r Runner) Pace(ctx context.Context, from, until int, interval time.Duration, session *ReadSession) (model.DayReceipt, error) {
	if until == 0 {
		until = maxRunDays
	}
	if ctx == nil || interval <= 0 || from < 0 || until <= from || until > maxRunDays {
		return model.DayReceipt{}, errors.New("earth: pace requires context, positive interval and a valid day interval")
	}
	if err := ctx.Err(); err != nil {
		return model.DayReceipt{}, err
	}
	a, err := r.open(-1, false)
	if err != nil {
		return model.DayReceipt{}, err
	}
	var attached bool
	defer func() {
		if attached {
			session.endPace()
		}
	}()
	hooks := native.PaceHooks{}
	if session != nil {
		hooks.Opened = func(history native.History) error {
			if err := session.beginPace(a.out, a.source, history); err != nil {
				return err
			}
			attached = true
			return nil
		}
		hooks.Committed = session.publishPace
	}
	done, err := a.native.Pace(ctx, from, until, interval, hooks)
	if err != nil {
		return done, err
	}
	return done, a.checkpoint(done)
}

func (s *ReadSession) beginPace(out string, source Source, history native.History) error {
	writing, err := os.Stat(out)
	if err != nil {
		return err
	}
	reading, err := os.Stat(filepath.Dir(s.checkpointDir))
	if err != nil {
		return err
	}
	if !os.SameFile(writing, reading) {
		return errors.New("earth: pace read session belongs to another archive directory")
	}
	s.headMu.Lock()
	defer s.headMu.Unlock()
	if s.pacing {
		return errors.New("earth: read session already attached to a pace writer")
	}
	if s.info.Source.InputSHA256 != source.InputSHA256 || s.info.WorldHash != history.WorldHash ||
		s.info.AionID != history.AionID || s.info.RunID != history.RunID || s.info.HeadAnchor != history.Head ||
		s.info.HeadDay != len(history.Days) || len(history.Cuts) != len(history.Days)+1 ||
		!reflect.DeepEqual(s.history.Initial, history.Initial) ||
		!reflect.DeepEqual(s.history.Days, history.Days) || !reflect.DeepEqual(s.history.Cuts, history.Cuts) {
		return errors.New("earth: pace session does not match the complete opening source and prefix")
	}
	s.pacing = true
	return nil
}

func (s *ReadSession) endPace() {
	s.headMu.Lock()
	s.pacing = false
	s.headMu.Unlock()
}

// publishPace is deliberately private: only the native ACK callback above can
// extend a read session. A caller cannot publish a fabricated receipt or cut.
func (s *ReadSession) publishPace(receipt model.DayReceipt, anchor chronos.PrefixAnchor) error {
	s.headMu.Lock()
	defer s.headMu.Unlock()
	if !s.pacing || receipt.Day != s.info.HeadDay+1 || anchor.Position != s.info.HeadAnchor.Position+2 {
		return fmt.Errorf("earth: pace day %d does not extend its read session", receipt.Day)
	}
	receipt.Budget.Process = maps.Clone(receipt.Budget.Process)
	s.history.Days = append(s.history.Days, receipt)
	s.history.Cuts = append(s.history.Cuts, anchor)
	s.history.Head = anchor
	s.info.HeadDay = receipt.Day
	s.info.HeadStateSHA256 = receipt.StateSHA256
	s.info.HeadAnchor = anchor
	if s.updates != nil {
		close(s.updates)
	}
	s.updates = make(chan struct{})
	return nil
}

// ReadUpdates closes when the next committed head becomes visible. Subscribe
// before reading Info to avoid losing an update between those two calls.
func (s *ReadSession) ReadUpdates() <-chan struct{} {
	if s == nil {
		return nil
	}
	s.headMu.Lock()
	defer s.headMu.Unlock()
	if s.updates == nil {
		s.updates = make(chan struct{})
	}
	return s.updates
}
