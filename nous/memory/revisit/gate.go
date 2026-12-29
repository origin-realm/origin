// Package revisit meters extra attempts at actions that an earlier refusal still suppresses.
package revisit

import (
	"encoding/json"
	"errors"
)

// Eligibility describes what the caller already knows about an opportunity.
type Eligibility uint64

// Retryable means the same action is still suppressed by a temporary refusal
// and the caller knows it is safe, reversible, and repeatable. No other value
// is eligible.
const Retryable Eligibility = 1

// Gate tracks one ordered opportunity stream and one budget across all action
// keys in that stream. The zero value grants nothing. Serialize access and
// keep a single live owner; a copy or JSON snapshot is not a separate budget.
type Gate struct {
	every        uint64
	limit        uint64
	lastPosition uint64
	qualified    uint64
}

// New sets the grant interval in eligible opportunities and the maximum total
// number of grants. A zero interval or limit disables the gate.
func New(every, limit uint64) Gate {
	return Gate{every: every, limit: limit}
}

// Consider consumes a new positive position, even if it is ineligible. Gaps
// do not create opportunities. Repeated or earlier positions do not advance
// the cadence or spend budget. A true result has already spent one grant.
func (g *Gate) Consider(position uint64, eligibility Eligibility) bool {
	if g.every == 0 || g.limit == 0 || position <= g.lastPosition {
		return false
	}
	g.lastPosition = position
	if eligibility != Retryable || g.Spent() == g.limit {
		return false
	}
	// There can be at most one qualifying opportunity per positive position,
	// so qualified was strictly below position and this increment cannot wrap.
	g.qualified++
	return g.qualified%g.every == 0
}

// Spent returns the number of grants already charged, regardless of outcome.
func (g Gate) Spent() uint64 {
	if g.every == 0 {
		return 0
	}
	return g.qualified / g.every
}

type snapshot struct {
	Every        *uint64 `json:"every"`
	Limit        *uint64 `json:"limit"`
	LastPosition *uint64 `json:"last_position"`
	Qualified    *uint64 `json:"qualified"`
}

// MarshalJSON encodes the configuration and all progress without narrowing the
// counters. Commit the snapshot to durable storage before attempting a grant.
func (g Gate) MarshalJSON() ([]byte, error) {
	return json.Marshal(snapshot{
		Every:        &g.every,
		Limit:        &g.limit,
		LastPosition: &g.lastPosition,
		Qualified:    &g.qualified,
	})
}

// UnmarshalJSON restores one snapshot. It rejects incomplete or inconsistent
// state but cannot determine whether a valid snapshot is authentic or current.
func (g *Gate) UnmarshalJSON(data []byte) error {
	var saved snapshot
	if err := json.Unmarshal(data, &saved); err != nil {
		return err
	}
	if saved.Every == nil || saved.Limit == nil || saved.LastPosition == nil || saved.Qualified == nil {
		return errors.New("revisit: incomplete gate snapshot")
	}
	restored := Gate{
		every:        *saved.Every,
		limit:        *saved.Limit,
		lastPosition: *saved.LastPosition,
		qualified:    *saved.Qualified,
	}
	if !restored.valid() {
		return errors.New("revisit: inconsistent gate snapshot")
	}
	*g = restored
	return nil
}

func (g Gate) valid() bool {
	if g.every == 0 || g.limit == 0 {
		return g.lastPosition == 0 && g.qualified == 0
	}
	spent := g.Spent()
	return g.qualified <= g.lastPosition &&
		(spent < g.limit || (spent == g.limit && g.qualified%g.every == 0))
}
