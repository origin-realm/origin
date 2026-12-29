package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

// Use only the verified journal. Re-run the same plans with a precisely
// specified physical interaction removed; do not ask a model a hypothetical.
// Missing decisions from a person who died earlier in the actual record
// censor the shadow at that dawn, rather than inventing a plan.
type fate struct {
	ID    int
	Day   int // 0 = no death in the observed interval
	Cause string
}
type dependence struct {
	Source, Receiver int // source 0: omit all other people's fire/gifts/teaching for this receiver
	FirstDay         int
	SourceDeed       uint64
	Benefit          string
	WouldDie         int
	Cause            string
	CensoredAt       int
}
type winterEffects struct {
	Version     int
	Run         string
	Days, Alive int
	Fate        []fate
	Checks      []dependence
}

func (h *winterHost) effects(out io.Writer) error {
	if len(active(h.state)) != 0 || len(h.rounds) == 0 || h.state.Day != h.state.LastDay+1 {
		return errors.New("effects requires the full winter; finish serve first")
	}
	result := winterEffects{Version: h.version(), Run: string(h.run), Days: h.state.LastDay}
	for i, p := range h.state.People {
		id := i + 1
		if p.Dead == "" {
			result.Alive++
		}
		f := fate{ID: id, Cause: p.Dead}
		sources := map[int]dependence{}
		for _, r := range h.rounds {
			for _, e := range r.Entries {
				for _, l := range e.People {
					if l.ID != id {
						continue
					}
					if l.Death != "" {
						f.Day = e.Day
					}
					if len(l.Help) != len(l.Providers) {
						return fmt.Errorf("day %d resident %d: no support provenance", e.Day, id)
					}
					for k, src := range l.Providers {
						for _, who := range []int{src, 0} {
							if _, ok := sources[who]; !ok {
								sources[who] = dependence{Source: who, Receiver: id, FirstDay: e.Day, SourceDeed: uint64(r.SettlePosition), Benefit: l.Help[k]}
							}
						}
					}
				}
			}
		}
		result.Fate = append(result.Fate, f)
		for src := 0; src <= len(h.state.People); src++ {
			link, ok := sources[src]
			if !ok {
				continue
			}
			s := h.initial()
			for _, r := range h.rounds {
				if s.Day != r.Asks[0].Day {
					return errors.New("shadow round does not align with factual dawn")
				}
				for _, live := range active(s) {
					if !slices.ContainsFunc(r.Answers, func(a Answer) bool { return a.ID == live }) {
						link.CensoredAt = s.Day
						break
					}
				}
				if link.CensoredAt != 0 {
					break
				}
				days := advance(&s, r.Answers, h.weather.Days, omission{src, id})
				for _, e := range days {
					for _, l := range e.People {
						if l.ID == id && l.Death != "" {
							link.WouldDie = e.Day
							link.Cause = l.Death
						}
					}
				}
				if link.WouldDie > 0 || (f.Day > 0 && s.Day > f.Day) {
					break
				}
			}
			result.Checks = append(result.Checks, link)
		}
	}
	return json.NewEncoder(out).Encode(result)
}
