package bellquay

import "github.com/origin-realm/origin/proto/spec"

// PairChoice is one locally witnessed decision. A pass has no native action.
// Parent is the opening pin or the other keeper's preceding decision pin.
type PairChoice struct {
	Frame      KeeperFrame      `json:"frame"`
	Delivery   spec.EventID     `json:"delivery_event"`
	ObservedAt spec.WorldMoment `json:"observed_at"`
	Parent     spec.Hash        `json:"parent_sha256"`
	Answer     string           `json:"answer"`
	Pin        spec.Hash        `json:"decision_sha256"`
	After      VisitHead        `json:"after"`
}

const PairReportVersion = "origin.bell-quay.pair/1"

// PairReport belongs to the operator. A second chooser receives only their
// own KeeperFrame, never this report or the first keeper's answer.
type PairReport struct {
	Version   string       `json:"v"`
	Run       spec.RunID   `json:"run"`
	Scripture spec.Hash    `json:"scripture"`
	StartPin  spec.Hash    `json:"start_sha256"`
	Before    VisitHead    `json:"before"`
	Choices   []PairChoice `json:"choices"`
	Next      string       `json:"next,omitempty"`
	After     VisitHead    `json:"after"`
	Pin       spec.Hash    `json:"proof_sha256"`
	Notice    Notice       `json:"notice"`
}
