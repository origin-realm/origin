package pack

// PerspectiveFrame is the optional "perspective" entry of a world's View.
// It describes the completed step At. The public dual-history reading
// uses active PerspectivePublic records. Only a unique, stable actor ID
// can attribute an action; a public register without an ID can report
// observations alone. Public is a disclosure boundary: never put private observations, raw
// replies, or fields whose presence is private in this scope.
type PerspectiveFrame struct {
	At     int                `json:"at"`
	Actors []PerspectiveActor `json:"actors"`
}

// PerspectiveScene is the optional, public "atlas_scene" entry of a world's View.
// It speaks only from the completed state being viewed, not as a seat,
// and cannot change a history. Leave Offers empty when there is no next move.
// Line and offer labels are single lines of 1–120 and 1–36 Unicode code points,
// respectively, with no control characters or bidirectional formatting.
// At most three offers may be listed, with unique labels and control/value pairs.
type PerspectiveScene struct {
	Line   string             `json:"line"`
	Offers []PerspectiveOffer `json:"offers,omitempty"`
}

// PerspectiveOffer selects one existing fork control. Value is a listed,
// nonempty string choice or a native bool for a boolean control that admits it.
// A label does not promise admission or an outcome; the ordinary fork checks
// and the world's rules still govern what happens.
type PerspectiveOffer struct {
	Label   string `json:"label"`
	Control string `json:"control"`
	Value   any    `json:"value"`
}

type PerspectiveScope string

const (
	PerspectiveSeat   PerspectiveScope = "seat"   // What the seat can observe for its next action.
	PerspectivePublic PerspectiveScope = "public" // What the public record says, not a private perception.
	PerspectiveSensed PerspectiveScope = "sensed" // Observation delivered before the action entering this frame.
)

type PerspectiveActor struct {
	ID     string                   `json:"id"`
	Label  string                   `json:"label"`
	Scope  PerspectiveScope         `json:"scope"`
	Active bool                     `json:"active"`
	Seen   []PerspectiveObservation `json:"seen"`
	Action *PerspectiveAction       `json:"action,omitempty"`
	Field  *PerspectiveField        `json:"field,omitempty"`
}

type PerspectiveObservation struct {
	Label string `json:"label"`
	Value any    `json:"value"`
	Unit  string `json:"unit,omitempty"`
}

type PerspectiveAction struct {
	Label  string `json:"label"`
	Result string `json:"result,omitempty"`
	At     int    `json:"at"`
}

type PerspectiveField struct {
	Rows    int               `json:"rows"`
	Cols    int               `json:"cols"`
	Values  []int             `json:"values"` // Row-major; rows increase upwards, first cell at Origin.
	Origin  [2]int            `json:"origin"`
	Here    [2]int            `json:"here"`
	Wrap    int               `json:"wrap,omitempty"` // Column modulus; rows do not wrap.
	Control string            `json:"control"`
	Moves   []PerspectiveMove `json:"moves"`
	Unit    string            `json:"unit"`

	Target *[2]int `json:"target,omitempty"` // Known absolute coordinates, not necessarily inside this window.
}

type PerspectiveMove struct {
	Value string `json:"value"`
	DR    int    `json:"dr"`
	DC    int    `json:"dc"`
}
