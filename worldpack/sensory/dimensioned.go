package sensory

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

const ExchangePath = "entities.sensory-cell.exchange"
const subjectExchange = "subject.exchange"

// Exchange is an exact synthetic engineering ledger, not an empirical
// organism. Measurement is used only for its decimal/unit writing contract.
// The floor object carrier does not install Terra or new kernel dimensions.
// All fields are sealed and independently validated by the example laws.
type Exchange struct {
	Chemical         spec.Measurement `json:"chemical"`
	Elapsed          spec.Measurement `json:"elapsed"`
	Heat             spec.Measurement `json:"heat"`
	MaintenancePower spec.Measurement `json:"maintenance_power"`
	Reserve          spec.Measurement `json:"reserve"`
	Source           spec.Measurement `json:"source"`
	SpecificEnergy   spec.Measurement `json:"specific_energy"`
	Step             spec.Measurement `json:"step"`
	Waste            spec.Measurement `json:"waste"`
}

func initialExchange() Exchange {
	return Exchange{
		Chemical:         spec.Measurement{Digits: 24, Position: 3, Unit: "joule"},
		Elapsed:          spec.Measurement{Unit: "second"},
		Heat:             spec.Measurement{Position: 3, Unit: "joule"},
		MaintenancePower: spec.Measurement{Digits: 5, Position: 4, Unit: "watt"},
		Reserve:          spec.Measurement{Digits: 18, Position: 3, Unit: "joule"},
		Source:           spec.Measurement{Digits: 6, Position: 6, Unit: "kilogram"},
		SpecificEnergy:   spec.Measurement{Digits: 4000, Unit: "joule/kilogram"},
		Step:             spec.Measurement{Digits: 2, Unit: "second"},
		Waste:            spec.Measurement{Position: 6, Unit: "kilogram"},
	}
}

// Valid refuses unsupported scale, dimension, stock and arithmetic inputs
// before multiplication/addition. Support is deliberately bounded; there is
// no implicit conversion, float rounding or user-supplied chemistry model.
func (e Exchange) Valid() error {
	for _, x := range []struct {
		v             spec.Measurement
		unit          string
		position, max int64
	}{
		{e.Chemical, "joule", 3, 24}, {e.Elapsed, "second", 0, 56},
		{e.Heat, "joule", 3, 42}, {e.Reserve, "joule", 3, 64},
		{e.Source, "kilogram", 6, 6}, {e.Waste, "kilogram", 6, 6},
	} {
		if x.v.Unit != x.unit || x.v.Position != x.position || x.v.Digits < 0 || x.v.Digits > x.max {
			return fmt.Errorf("sensory: exchange dimension/scale/support refusal: %+v", x.v)
		}
	}
	initial := initialExchange()
	if e.Step != initial.Step || e.MaintenancePower != initial.MaintenancePower || e.SpecificEnergy != initial.SpecificEnergy {
		return fmt.Errorf("sensory: exchange constants outside declared support")
	}
	if e.Elapsed.Digits%2 != 0 || e.Source.Digits+e.Waste.Digits != 6 ||
		e.Chemical.Digits != 4*e.Source.Digits || e.Chemical.Digits+e.Reserve.Digits+e.Heat.Digits != 42 {
		return fmt.Errorf("sensory: exchange ledger does not conserve matter/energy or elapsed steps")
	}
	return nil
}

func exchangeValue(value any) (Exchange, error) {
	raw, err := spec.CanonicalBytes(value)
	if err != nil {
		return Exchange{}, err
	}
	var e Exchange
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&e); err != nil {
		return Exchange{}, err
	}
	// Canonical equality also rejects missing fields (including zero fields)
	// and nulls that encoding/json otherwise silently turns into zero values.
	want, err := spec.CanonicalBytes(e)
	if err != nil {
		return Exchange{}, err
	}
	if !bytes.Equal(raw, want) {
		return Exchange{}, fmt.Errorf("sensory: incomplete exchange writing")
	}
	return e, e.Valid()
}

// ExchangeFacts reads the authoritative physical ledger, never a reconstruction
// from the old report counters. Only dimensioned-exchange-v1 has this path.
func ExchangeFacts(world *kernel.Runtime) (Exchange, error) {
	fact, err := world.Behold(ExchangePath)
	if err != nil {
		return Exchange{}, err
	}
	return exchangeValue(fact.Value)
}

func dimensionedImplementation(old string) string { return old + "/dimensioned-exchange-v1" }

func dimensionedReads() []string {
	return []string{SubjectAlphaLigand, SubjectAlphaSite, SubjectAlphaSubstrate,
		SubjectBase, SubjectBetaLigand, SubjectBetaSite, SubjectBetaSubstrate,
		SubjectClampHigh, SubjectClampLow, SubjectCollapsed, SubjectDrawn,
		SubjectEnergy, SubjectHeading, SubjectIntake, SubjectMotor, SubjectSensor,
		SubjectSite, SubjectSpend, SubjectSwitch, subjectExchange}
}

func dimensionedWrites(_ []string) []string { return dimensionedReads() }

func dimensionedRealm(realm spec.Realm, field Field) (spec.Realm, error) {
	expected, err := FieldFor(ScenarioDimensioned)
	if err != nil {
		return spec.Realm{}, err
	}
	if field != expected {
		return spec.Realm{}, fmt.Errorf("sensory: dimensioned source outside declared support")
	}
	realm.Identity.AionID = "hosted.author.soliii-sensory-life.dimensioned-exchange-v1"
	realm.Identity.Name = "Synthetic Dimensioned Exchange"
	realm.Time.Clock.Nanoseconds = 2_000_000_000
	realm.Time.SimulationRegimes[0].Resolution = "two seconds per moment"
	raw, err := json.Marshal(initialExchange())
	if err != nil {
		return spec.Realm{}, err
	}
	realm.Genesis.InitialEntities[0].Components["exchange"] = raw
	realm.Ontology.Components = append(realm.Ontology.Components, spec.ComponentDeclaration{
		ComponentID: "exchange", Kind: spec.ValueObject, Default: raw,
	})
	realm.Ontology.Archetypes[0].Required = append(realm.Ontology.Archetypes[0].Required, "exchange")
	sortComponents(realm.Ontology.Archetypes[0].Required)
	for index, old := range realm.Laws.Laws {
		realm.Laws.Laws[index] = law(old.LawID, old.Governs[0], dimensionedImplementation(old.Implementation), dimensionedReads(), dimensionedWrites(nil))
	}
	return realm, nil
}

func dimensionedBindings(bindings kernel.RuntimeBindings) kernel.RuntimeBindings {
	for _, old := range []string{DriverImplementation, RunImplementation, TumbleImplementation, FeedImplementation, HoldImplementation} {
		implementation := old
		bindings.Laws[dimensionedImplementation(old)] = func(i genesis.LawInvocation) (genesis.LawImplementationResult, error) {
			return exchangeLaw(i, implementation)
		}
	}
	return bindings
}

func exchangeLaw(i genesis.LawInvocation, action string) (genesis.LawImplementationResult, error) {
	fail := func(err error) (genesis.LawImplementationResult, error) {
		return genesis.LawImplementationResult{}, err
	}
	e, err := exchangeValue(i.Reads[subjectExchange])
	if err != nil {
		return fail(err)
	}
	v := map[string]int64{}
	for _, path := range dimensionedReads() {
		if path == subjectExchange {
			continue
		}
		n, err := readWhole(i, path)
		if err != nil {
			return fail(err)
		}
		// Refuse unsupported magnitudes before any arithmetic. Field-specific
		// checks below additionally constrain all operative quantities.
		if n < -1 || n > 4096 {
			return fail(fmt.Errorf("sensory: normalized support refusal at %s", path))
		}
		v[path] = n
	}
	if err := exchangeMirrors(e, v); err != nil {
		return fail(err)
	}
	if i.Moment >= MomentBudget {
		return fail(fmt.Errorf("sensory: exchange moment outside support"))
	}
	if action == DriverImplementation {
		if e.Elapsed.Digits != int64(i.Moment)*2 {
			return fail(fmt.Errorf("sensory: exchange duplicate/skipped maintenance interval"))
		}
		e.Elapsed.Digits += e.Step.Digits
		if v[SubjectCollapsed] == 0 {
			// 5*10^-4 watt * 2 second * 10^3 mJ/joule = 1 mJ.
			demand := e.MaintenancePower.Digits * e.Step.Digits / 10
			paid := smaller(e.Reserve.Digits, demand)
			e.Reserve.Digits -= paid
			e.Heat.Digits += paid
			v[SubjectSpend] += paid
			v[SubjectClampLow] += demand - paid
			if e.Reserve.Digits == 0 {
				v[SubjectCollapsed] = 1
			}
		}
		v[SubjectSensor] = LigandAt(v[SubjectSite], 0, 8, 56, 2, 0)
	} else {
		if e.Elapsed.Digits != (int64(i.Moment)+1)*2 {
			return fail(fmt.Errorf("sensory: action requires completed maintenance interval"))
		}
		if v[SubjectCollapsed] != 0 {
			return fail(genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "collapsed body"))
		}
		var work, drawn int64
		switch action {
		case RunImplementation, TumbleImplementation:
			if v[SubjectMotor] == 0 {
				return fail(genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "motor disabled"))
			}
			work = 1
			if action == RunImplementation {
				work = 2
				next := v[SubjectSite] + v[SubjectHeading]
				if next < 0 || next > 16 {
					return fail(genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "lane boundary"))
				}
				v[SubjectSite] = next
			} else {
				v[SubjectHeading] = -v[SubjectHeading]
			}
		case FeedImplementation:
			work = 1
			if v[SubjectSite] != 8 || e.Source.Digits == 0 {
				return fail(genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "no substrate within reach"))
			}
			drawn = smaller(2, e.Source.Digits)
		case HoldImplementation:
		default:
			return fail(fmt.Errorf("sensory: unsupported dimensioned law %q", action))
		}
		if e.Reserve.Digits < work {
			return fail(genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "insufficient energy"))
		}
		// Exact 4000 J/kg * drawn*10^-6 kg, expressed in 10^-3 J.
		released := e.SpecificEnergy.Digits * drawn / 1000
		gain := 3 * drawn
		e.Source.Digits -= drawn
		e.Chemical.Digits -= released
		e.Waste.Digits += drawn
		e.Reserve.Digits += gain - work
		e.Heat.Digits += work + released - gain
		if e.Reserve.Digits > 64 {
			overflow := e.Reserve.Digits - 64
			e.Heat.Digits += overflow
			v[SubjectClampHigh] += overflow
			e.Reserve.Digits = 64
		}
		v[SubjectIntake] += gain
		v[SubjectSpend] += work
	}
	v[SubjectEnergy] = e.Reserve.Digits
	v[SubjectAlphaSubstrate] = e.Source.Digits
	v[SubjectDrawn] = e.Waste.Digits
	if err := e.Valid(); err != nil {
		return fail(err)
	}
	if err := exchangeMirrors(e, v); err != nil {
		return fail(err)
	}
	// Floor objects must use the canonical JSON object carrier. A custom Go
	// struct is not a reusable owned object across the store/executor boundary.
	raw, err := json.Marshal(e)
	if err != nil {
		return fail(err)
	}
	object, err := spec.CanonicalValue(json.RawMessage(raw))
	if err != nil {
		return fail(err)
	}
	values := map[string]any{subjectExchange: object}
	for path, n := range v {
		values[path] = n
	}
	return genesis.LawImplementationResult{Values: values}, nil
}

func exchangeMirrors(e Exchange, v map[string]int64) error {
	if v[SubjectEnergy] != e.Reserve.Digits || v[SubjectAlphaSubstrate] != e.Source.Digits ||
		v[SubjectDrawn] != e.Waste.Digits || v[SubjectIntake] != 3*e.Waste.Digits ||
		v[SubjectSpend] < 0 || v[SubjectClampHigh] < 0 || v[SubjectClampLow] < 0 ||
		e.Heat.Digits != v[SubjectSpend]+v[SubjectClampHigh]+e.Waste.Digits ||
		v[SubjectBetaSubstrate] != 0 || v[SubjectAlphaSite] != 8 || v[SubjectBetaSite] != 2 ||
		v[SubjectAlphaLigand] != 56 || v[SubjectBetaLigand] != 0 || v[SubjectBase] != 0 || v[SubjectSwitch] != 0 ||
		v[SubjectSite] < 0 || v[SubjectSite] > 16 || (v[SubjectHeading] != 1 && v[SubjectHeading] != -1) ||
		v[SubjectMotor] < 0 || v[SubjectMotor] > 1 || v[SubjectCollapsed] < 0 || v[SubjectCollapsed] > 1 ||
		(v[SubjectCollapsed] == 1 && e.Reserve.Digits != 0) || v[SubjectSensor] < 0 || v[SubjectSensor] > 63 {
		return fmt.Errorf("sensory: dimensioned normalized projection/support mismatch")
	}
	return nil
}
