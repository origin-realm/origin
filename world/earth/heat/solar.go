package heat

import (
	"math"
	"sync"

	"github.com/origin-realm/origin/world/earth/heat/profile"
)

const (
	daysPerYear   = profile.DaysPerYear
	secondsPerDay = 86_400
	degrees       = math.Pi / 180
)

type radiation struct {
	toaMW, surfaceMW, unrealizedMW int32
}

// Tables are immutable and shared by every longitude and subsequent year.
var (
	solar5  = sync.OnceValues(func() (*profile.Calendar, error) { return profile.NewLegacyCalendar(36) })
	solar05 = sync.OnceValues(func() (*profile.Calendar, error) { return profile.NewLegacyCalendar(360) })
)
