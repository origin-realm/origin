package sensory

import (
	"maps"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

// Execution is one complete sealed execution: configuration, habitat, realm, host
// offering and law bindings. Every entry point builds one before touching a
// journal.
type Execution struct {
	config   Config
	field    Field
	realm    spec.Realm
	host     genesis.HostRegistry
	bindings kernel.RuntimeBindings
}

func newExecution(config Config, field Field) (Execution, error) {
	realm, err := Realm(config, field)
	if err != nil {
		return Execution{}, err
	}
	host, err := HostRegistry(config)
	if err != nil {
		return Execution{}, err
	}
	bindings := Bindings()
	if config.Body == BodyDimensioned {
		bindings = dimensionedBindings(bindings)
	}
	if config.Body == BodyProducer {
		bindings = producerBindings(bindings)
	}
	return Execution{config: config, field: field, realm: realm, host: host, bindings: bindings}, nil
}

// PlanFor builds the sealed execution for one configuration from the scenario
// table alone.
func PlanFor(config Config) (Execution, error) {
	field, err := FieldFor(config.Scenario)
	if err != nil {
		return Execution{}, err
	}
	return newExecution(config, field)
}

// PlanWithField builds an execution over a varied habitat. It exists for the
// information-boundary control and never runs on the sealed on-disk path.
func PlanWithField(config Config, field Field) (Execution, error) { return newExecution(config, field) }

// Receipt is one moment of the trace: what the controller was permitted to
// sense, what it chose, what the world admitted, and the resulting body and
// resource state.
type Receipt struct {
	Moment       spec.WorldMoment `json:"moment"`
	Sensed       Sensed           `json:"sensed"`
	Choice       string           `json:"choice"`
	Outcome      string           `json:"outcome"`
	Reason       string           `json:"reason,omitempty"`
	BasalCharge  int64            `json:"basal_charge"`
	Displacement int64            `json:"displacement"`
	Uptake       int64            `json:"uptake"`
	EnergyDelta  int64            `json:"energy_delta"`
	World        State            `json:"world"`
}

// Config and Field return the immutable value inputs of this execution.
func (execution Execution) Config() Config { return execution.config }

func (execution Execution) Field() Field { return execution.field }

// Scripture renders the declaration used by the same execution.
func (execution Execution) Scripture() ([]byte, error) { return Scripture(execution.realm) }

// RuntimeInputs supplies the registry and detached bindings for the author's
// persistent runtime. Caller edits cannot change this execution.
func (execution Execution) RuntimeInputs() (genesis.HostRegistry, kernel.RuntimeBindings) {
	return execution.host, kernel.RuntimeBindings{
		Laws:          maps.Clone(execution.bindings.Laws),
		Materializers: maps.Clone(execution.bindings.Materializers),
		Projections:   maps.Clone(execution.bindings.Projections),
		Transforms:    maps.Clone(execution.bindings.Transforms),
	}
}

// MomentReceipt records the observable result of one native moment.
func MomentReceipt(moment spec.WorldMoment, sensed Sensed, choice string, outcome resident.Outcome, before, after State) Receipt {
	basal := int64(0)
	if before.Collapsed == 0 {
		basal = BasalCost
		if before.Energy < BasalCost {
			basal = before.Energy
		}
	}
	return Receipt{
		Moment: moment, Sensed: sensed, Choice: choice,
		Outcome: outcome.Type, Reason: outcome.Reason,
		BasalCharge:  basal,
		Displacement: after.Site - before.Site,
		Uptake:       after.Drawn - before.Drawn,
		EnergyDelta:  after.Energy - before.Energy,
		World:        after,
	}
}
