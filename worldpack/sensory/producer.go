package sensory

import (
	"fmt"
	"sort"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// This identity is an AUTHORED RU/EU allocation experiment, not carbon,
// metabolism or a calibrated ecosystem. Biological interpretation belongs to
// N07. Basal cost is per opportunity, not per second of metabolism.
const (
	ProducerAionID           spec.RealmID = "hosted.author.soliii-sensory-life.producer-coupled-v1"
	producerInitialR         int64        = 12
	producerInitialP         int64        = 4
	producerMass             int64        = producerInitialR + producerInitialP
	producerSecond           int64        = 1_000_000_000
	SubjectPrecursor                      = "subject.precursor"
	SubjectProductionCut                  = "subject.production-cut"
	subjectProductionStep                 = "subject.production-step-ns"
	subjectProductionLimit                = "subject.production-limit"
	subjectProductionControl              = "subject.production-control"
	PrecursorPath                         = "entities.sensory-cell.precursor"
	ProductionCutPath                     = "entities.sensory-cell.production-cut"
)

// ProducerState is a read-only report of the two new authoritative facts.
// P is ONLY State.AlphaSubstrate; X is ONLY State.Drawn. There is no mirrored
// food ledger. Cut counts committed production stages, NOT completed moments.
type ProducerState struct {
	Precursor int64 `json:"precursor"`
	Cut       int64 `json:"cut"`
}

func producerImplementation(old string) string { return old + "/producer-coupled-v1" }

func producerReads() []string {
	paths := []string{
		SubjectAlphaLigand, SubjectAlphaSite, SubjectAlphaSubstrate,
		SubjectBase, SubjectBetaLigand, SubjectBetaSite, SubjectBetaSubstrate,
		SubjectClampHigh, SubjectClampLow, SubjectCollapsed, SubjectDrawn,
		SubjectEnergy, SubjectHeading, SubjectIntake, SubjectMotor, SubjectSensor,
		SubjectSite, SubjectSpend, SubjectSwitch, SubjectPrecursor,
		SubjectProductionCut, subjectProductionStep, subjectProductionLimit,
		subjectProductionControl,
	}
	sort.Strings(paths)
	return paths
}

func producerBaseWrites(action string) ([]string, error) {
	switch action {
	case DriverImplementation:
		return driverWrites, nil
	case RunImplementation:
		return runWrites, nil
	case TumbleImplementation:
		return tumbleWrites, nil
	case FeedImplementation:
		return feedWrites, nil
	case HoldImplementation:
		return holdWrites, nil
	default:
		return nil, fmt.Errorf("sensory: unsupported producer action %q", action)
	}
}

func producerWrites(action string, original []string) []string {
	paths := append([]string(nil), original...)
	if action == DriverImplementation {
		paths = append(paths, SubjectAlphaSubstrate, SubjectPrecursor, SubjectProductionCut)
	}
	sort.Strings(paths)
	return paths
}

func producerRealm(realm spec.Realm, field Field) (spec.Realm, error) {
	expected, err := FieldFor(ScenarioProducer)
	if err != nil {
		return spec.Realm{}, err
	}
	if field != expected {
		return spec.Realm{}, fmt.Errorf("sensory: producer source outside declared support")
	}
	realm.Identity.AionID = ProducerAionID
	realm.Identity.Name = "Authored Same-Stock RU/EU Coupling"
	// A sealed finite schedule: 28 opportunities, each one declared second,
	// alpha=1/second, ell=1, q=1 RU. A different schedule is a new experiment.
	realm.Time.SimulationRegimes[0].Resolution = "one authored second per opportunity; basal-per-opportunity"
	for _, entry := range []struct {
		id                 spec.ComponentID
		initial, low, high int64
	}{
		{"precursor", producerInitialR, 0, producerMass},
		{"production-cut", 0, 0, MomentBudget},
		{"production-step-ns", producerSecond, producerSecond, producerSecond},
		{"production-limit", MomentBudget, MomentBudget, MomentBudget},
		{"production-control", 1, 1, 1},
	} {
		raw := whole(entry.initial)
		realm.Genesis.InitialEntities[0].Components[entry.id] = raw
		realm.Ontology.Components = append(realm.Ontology.Components,
			bounded(entry.id, entry.low, entry.high, raw))
		realm.Ontology.Archetypes[0].Required = append(realm.Ontology.Archetypes[0].Required, entry.id)
	}
	sortComponents(realm.Ontology.Archetypes[0].Required)
	for index, old := range realm.Laws.Laws {
		realm.Laws.Laws[index] = law(old.LawID, old.Governs[0],
			producerImplementation(old.Implementation), producerReads(), producerWrites(old.Implementation, old.Writes))
	}
	return realm, nil
}

func producerBindings(bindings kernel.RuntimeBindings) kernel.RuntimeBindings {
	originals := bindings.Laws
	bindings.Laws = make(map[string]genesis.LawImplementation, len(originals))
	for name, original := range originals {
		action, implementation := name, original
		bindings.Laws[producerImplementation(action)] = func(i genesis.LawInvocation) (genesis.LawImplementationResult, error) {
			return producerLaw(i, action, implementation)
		}
	}
	return bindings
}

// productionTransfer is the exact discrete law, not an ODE integrator:
// q*floor(alpha*ell*dt*P*R/(q*M)), with q=1 RU and alpha=1/second.
// The bounded products fit int64. Fractional allocations stay in R; no hidden
// remainder is accumulated. Shorter steps are exposed only to arithmetic tests,
// not as extra resident opportunities under the sealed runtime identity.
func productionTransfer(r, p, stepNS, control int64) (int64, error) {
	if r < 0 || p < 0 || r > producerMass || p > producerMass || r+p > producerMass {
		return 0, fmt.Errorf("sensory: producer stock domain refusal")
	}
	if stepNS <= 0 || stepNS > producerSecond {
		return 0, fmt.Errorf("sensory: unsupported_reference_step")
	}
	if control < 0 || control > 1 {
		return 0, fmt.Errorf("sensory: producer control domain refusal")
	}
	return control * stepNS * p * r / (producerSecond * producerMass), nil
}

func producerLaw(i genesis.LawInvocation, action string, original genesis.LawImplementation) (genesis.LawImplementationResult, error) {
	stage := "before-law"
	fail := func(err error) (genesis.LawImplementationResult, error) {
		// Preserve the exact refusal and quantities, including typed denials.
		// This invocation has no committed deed ID yet. Use its actual moment
		// and prayer identity; missing IDs in direct probes are not invented.
		return genesis.LawImplementationResult{}, fmt.Errorf(
			"%w; moment=%d run=%q prayer=%q law=%q implementation=%q stage=%s",
			err, i.Moment, i.Prayer.RunID, i.Prayer.IntentID, i.Law.LawID,
			producerImplementation(action), stage)
	}
	if i.Moment >= MomentBudget {
		return fail(fmt.Errorf("sensory: producer moment outside sealed schedule"))
	}
	writes, err := producerBaseWrites(action)
	if err != nil {
		return fail(err)
	}
	// Own all scratch values: refusing this prayer must not change its reads,
	// nor any production stage already committed by an earlier prayer.
	v := make(map[string]int64)
	for _, path := range producerReads() {
		n, err := readWhole(i, path)
		if err != nil {
			return fail(err)
		}
		v[path] = n
	}
	if err := validateProducerValues(v); err != nil {
		return fail(err)
	}
	r, p := v[SubjectPrecursor], v[SubjectAlphaSubstrate]
	u := int64(0)
	if action == DriverImplementation {
		if v[SubjectProductionCut] != int64(i.Moment) {
			return fail(fmt.Errorf("sensory: duplicate/skipped production interval"))
		}
		var err error
		u, err = productionTransfer(r, p, v[subjectProductionStep], v[subjectProductionControl])
		if err != nil {
			return fail(err)
		}
		// Same P that feedLaw debits. Never substitute the genesis P here.
		v[SubjectPrecursor], v[SubjectAlphaSubstrate] = r-u, p+u
		v[SubjectProductionCut]++
	} else if v[SubjectProductionCut] != int64(i.Moment)+1 {
		return fail(fmt.Errorf("sensory: resident action requires the committed production stage"))
	}
	base := i
	base.Reads = make(map[string]any, len(v))
	for path, n := range v {
		base.Reads[path] = n
	}
	// The driver now pays maintenance and updates receptors. The host already
	// froze the prior-cut percept/proposal before invoking ProcessMoment.
	// Resident actions still use the original laws and cannot borrow feed
	// income to pay the maintenance that precedes them.
	stage = "law"
	out, err := original(base)
	if err != nil {
		return fail(err)
	}
	stage = "after-law"
	// Reject extra/missing outputs before budget checks. A compensated
	// shadow-stock attack must not smuggle a precursor write through feed.
	if len(out.Values) != len(writes) {
		return fail(fmt.Errorf("sensory: producer law result differs from its declared write surface"))
	}
	for _, path := range writes {
		value, present := out.Values[path]
		if !present {
			return fail(fmt.Errorf("sensory: producer law is missing declared write %s", path))
		}
		n, err := number(value)
		if err != nil {
			return fail(err)
		}
		v[path] = n
	}
	if action == DriverImplementation {
		out.Values[SubjectPrecursor] = r - u
		out.Values[SubjectAlphaSubstrate] = p + u
		out.Values[SubjectProductionCut] = int64(i.Moment) + 1
	}
	if err := validateProducerValues(v); err != nil {
		return fail(err)
	}
	return out, nil
}

func validateProducerValues(v map[string]int64) error {
	// Reject magnitudes before sums/products. The immutable schedule fields
	// have their own domain, rather than being silently clamped to a step.
	for _, path := range producerReads() {
		n, present := v[path]
		if !present {
			return fmt.Errorf("sensory: missing producer read %s", path)
		}
		if path == subjectProductionStep {
			if n != producerSecond {
				return fmt.Errorf("sensory: unsupported_reference_step: sealed identity requires one second")
			}
			continue
		}
		if n < -1 || n > LedgerCap {
			return fmt.Errorf("sensory: producer domain refusal at %s", path)
		}
	}
	if v[subjectProductionLimit] != MomentBudget || v[subjectProductionControl] != 1 ||
		v[SubjectProductionCut] < 0 || v[SubjectProductionCut] > MomentBudget {
		return fmt.Errorf("sensory: producer schedule mismatch")
	}
	if v[SubjectAlphaSite] != 8 || v[SubjectBetaSite] != 2 ||
		v[SubjectAlphaLigand] != 56 || v[SubjectBetaLigand] != 0 ||
		v[SubjectBase] != 0 || v[SubjectSwitch] != 0 ||
		v[SubjectSite] < 0 || v[SubjectSite] > SiteMax ||
		(v[SubjectHeading] != -1 && v[SubjectHeading] != 1) ||
		v[SubjectSensor] < 0 || v[SubjectSensor] > LigandCap ||
		v[SubjectMotor] < 0 || v[SubjectMotor] > 1 ||
		v[SubjectCollapsed] < 0 || v[SubjectCollapsed] > 1 ||
		(v[SubjectCollapsed] == 1 && v[SubjectEnergy] != 0) {
		return fmt.Errorf("sensory: producer habitat/body outside declared support")
	}
	return producerBudget(v[SubjectPrecursor], v[SubjectAlphaSubstrate], v[SubjectBetaSubstrate],
		v[SubjectDrawn], v[SubjectEnergy], v[SubjectIntake], v[SubjectSpend], v[SubjectClampHigh], v[SubjectClampLow])
}

func producerBudget(r, p, beta, x, energy, intake, spend, high, low int64) error {
	for _, n := range []int64{r, p, x} {
		if n < 0 || n > producerMass {
			return fmt.Errorf("sensory: producer stock domain refusal")
		}
	}
	for _, n := range []int64{intake, spend, high, low} {
		if n < 0 || n > LedgerCap {
			return fmt.Errorf("sensory: producer credit domain refusal")
		}
	}
	if beta != 0 || energy < 0 || energy > EnergyCap || r+p+x != producerMass ||
		intake != EnergyPerUnit*x || energy != InitialEnergy+intake-spend-high {
		return fmt.Errorf("sensory: budget_nonclosure: R=%d P=%d beta=%d X=%d E=%d intake=%d spend=%d high=%d",
			r, p, beta, x, energy, intake, spend, high)
	}
	return nil
}

// ProducerFacts reads R and the production stage from the runtime, never by
// subtracting a report's P/X from M. The ordinary Facts projection remains
// byte-compatible for old identities. A missing producer component is an error.
func ProducerFacts(world *kernel.Runtime) (State, error) {
	state, err := Facts(world)
	if err != nil {
		return State{}, err
	}
	production := &ProducerState{}
	for _, entry := range []struct {
		path   string
		target *int64
	}{{PrecursorPath, &production.Precursor}, {ProductionCutPath, &production.Cut}} {
		fact, err := world.Behold(entry.path)
		if err != nil {
			return State{}, err
		}
		if *entry.target, err = number(fact.Value); err != nil {
			return State{}, err
		}
	}
	state.Producer = production
	return state, nil
}

// Facts reads all components for the execution's body version.
func (execution Execution) Facts(world *kernel.Runtime) (State, error) {
	if execution.config.Body == BodyProducer {
		return ProducerFacts(world)
	}
	return Facts(world)
}
