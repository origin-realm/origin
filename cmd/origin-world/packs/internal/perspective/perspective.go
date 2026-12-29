// Package perspective retains the existing projection names for built-in packs.
package perspective

import "github.com/origin-realm/origin/worldpack/pack"

type (
	Frame       = pack.PerspectiveFrame
	Scope       = pack.PerspectiveScope
	Actor       = pack.PerspectiveActor
	Observation = pack.PerspectiveObservation
	Action      = pack.PerspectiveAction
	Field       = pack.PerspectiveField
	Move        = pack.PerspectiveMove
)

const (
	Seat   = pack.PerspectiveSeat
	Public = pack.PerspectivePublic
	Sensed = pack.PerspectiveSensed
)
