package sensory

import "fmt"

// BodyKind names an authored reserve, not a measured organism. The omitted
// value retains the original body's declaration and configuration bytes.
type BodyKind string

const (
	BodyDefault           BodyKind = ""
	BodyResourceDependent BodyKind = "resource-dependent-v1"
	BodyDimensioned       BodyKind = "dimensioned-exchange-v1"
	BodyProducer          BodyKind = "producer-coupled-v1"
)

// InitialEnergy is a body declaration, independent of habitat configuration.
// Prices, yield, capacity and the permitted senses remain those in model.go.
func (body BodyKind) InitialEnergy() (int64, error) {
	switch body {
	case BodyDefault, BodyProducer:
		return InitialEnergy, nil
	case BodyResourceDependent:
		return 22, nil
	case BodyDimensioned:
		return 18, nil // normalized 1 mJ quanta; see dimensioned.go
	default:
		return 0, fmt.Errorf("sensory: body %q is not authored", body)
	}
}
