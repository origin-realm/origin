package entry

import "encoding/json"

// Read previously recorded moves without making any new provider requests.
type decision struct {
	Seat     string          `json:"seat"`
	Provider string          `json:"provider"`
	Model    string          `json:"model"`
	Request  string          `json:"request"`
	Charge   int64           `json:"charge_nano_usd,omitempty"`
	Input    json.RawMessage `json:"input"`
}

var modelUnavailable = problem{"model_unavailable", "This version does not connect to models. Recorded actions can still be replayed from the ledger.", "If the original history was connected to a model, create a branch and continue with changes supplied by a person."}
