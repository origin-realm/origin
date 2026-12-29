package bellquay

import (
	"context"

	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

// KeeperFrame is the entire choice surface of the private shift. It contains
// no other keeper's identity, opaque source references or operator notice.
type KeeperFrame struct {
	Version int              `json:"version"`
	Turn    string           `json:"turn"`
	Keeper  string           `json:"keeper"`
	Moment  spec.WorldMoment `json:"moment"`
	Bell    string           `json:"bell"`
	Status  string           `json:"status"`
	Mine    bool             `json:"mine"`
	Choices [2]string        `json:"choices"`
}

// KeeperDecider answers once after the original journal has been released.
// "pass" leaves the world untouched. It is not a request to rest.
type KeeperDecider func(context.Context, KeeperFrame) (string, error)

// KeeperReport is an operator-only replay result, never a resident prompt.
// Decision is the cut after the personal choice. After may include one
// subsequent operator action, explicitly requested after a pass.
type KeeperReport struct {
	Version     string           `json:"v"`
	Run         spec.RunID       `json:"run"`
	Scripture   spec.Hash        `json:"scripture"`
	StartPin    spec.Hash        `json:"start_sha256"`
	DecisionPin spec.Hash        `json:"decision_sha256"`
	Pin         spec.Hash        `json:"proof_sha256"`
	Frame       KeeperFrame      `json:"frame"`
	Delivery    spec.EventID     `json:"delivery_event"`
	ObservedAt  spec.WorldMoment `json:"observed_at"`
	Answer      string           `json:"answer"`
	Before      VisitHead        `json:"before"`
	Decision    VisitHead        `json:"decision"`
	After       VisitHead        `json:"after"`
	Operator    string           `json:"operator_for,omitempty"`
	Notice      Notice           `json:"notice"`
}

const KeeperReportVersion = "origin.bell-quay.shift/1"

// A prepared record stays private. It binds the role-filtered frame to the
// resident's actual inputs, including the provenance not shown to a chooser.
type keeperSeat struct {
	Frame  KeeperFrame
	Record resident.Record
}
