package cistern

import (
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

// Adjust applies the authored amount. It returns the proposed level without
// clamping it; the caller enforces the cistern's invariant and records a denial.
func Adjust(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	var payload struct {
		Amount int64 `json:"amount"`
	}
	if err := json.Unmarshal(invocation.Prayer.Payload, &payload); err != nil {
		return genesis.LawImplementationResult{}, fmt.Errorf("cistern: decode amount: %w", err)
	}
	want := map[spec.VerbID]int64{VerbFill: 3, VerbDrain: 2, VerbOverfill: 5}[invocation.Prayer.VerbID]
	if want == 0 || payload.Amount != want {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "authored amount")
	}
	level, err := Whole(invocation.Reads[SubjectLevelPath])
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if invocation.Prayer.VerbID == VerbDrain {
		level -= payload.Amount
	} else {
		level += payload.Amount
	}
	return genesis.LawImplementationResult{Values: map[string]any{SubjectLevelPath: level}}, nil
}

// Whole reads an exact integer from a law or an observed fact.
func Whole(value any) (int64, error) {
	switch number := value.(type) {
	case int64:
		return number, nil
	case int:
		return int64(number), nil
	case json.Number:
		return number.Int64()
	case float64:
		whole := int64(number)
		if float64(whole) != number {
			return 0, fmt.Errorf("%v is not whole", number)
		}
		return whole, nil
	default:
		return 0, fmt.Errorf("%v (%T) is not a whole number", value, value)
	}
}
