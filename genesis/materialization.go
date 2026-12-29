package genesis

// This file turns a declared causal demand into committed detail. It computes
// commitments and proves refinement, but it cannot write State or CHRONOS.

import (
	"errors"
	"fmt"
	"sort"

	"github.com/origin-realm/origin/proto/spec"
)

// GeneratedDetail is normalized output from one exact materializer. Temporary
// output is explicitly marked and can never be promoted into authority.
type GeneratedDetail struct {
	Values    map[string]any
	Temporary bool
}

// MaterializationInvocation freezes every input the generator may consume.
type MaterializationInvocation struct {
	Region          spec.RegionSubstance
	DemandCause     spec.EventID
	Moment          spec.WorldMoment
	InputCommitment []spec.Hash
	Lot             spec.Lot
}

// MaterializerImplementation deterministically generates normalized detail.
type MaterializerImplementation func(MaterializationInvocation) (GeneratedDetail, error)

// ErrMaterializer marks a failure inside a selected materializer or its
// projection. The kernel classifies such a failure as a materializer defect
// and carves an error event for it rather than a denial.
var ErrMaterializer = errors.New("materializer: implementation failed")

// ProjectionImplementation maps detail onto the summary surface named by its
// refinement covenant.
type ProjectionImplementation func(map[string]any) (map[string]any, error)

// MaterializationPlan is the owned proof a kernel may turn into the adjacent
// tier events. Its Detail is keyed by concrete canonical state address.
type MaterializationPlan struct {
	Region           spec.RegionSubstance
	Refinement       spec.RefinementCommitment
	DemandPath       string
	DemandCause      spec.EventID
	Moment           spec.WorldMoment
	InputCommitments []spec.Hash
	Lot              spec.Lot
	Detail           map[string]any
	DetailHash       spec.Hash
	RefinementProof  spec.Hash
}

// Materializer binds declared regions to exact generators and projections.
type Materializer struct {
	regions       map[string]spec.RegionSubstance
	refinements   map[spec.RegionID]spec.RefinementCommitment
	implementers  map[string]MaterializerImplementation
	projections   map[string]ProjectionImplementation
	validateWrite func(string, any) error
	catalog       spec.SemanticFieldCatalog

	// genesisComplete carries the declared absence of a materialization
	// frontier, so a demand that should be impossible is caught as the
	// contradiction it is rather than as an unclaimed path.
	genesisComplete bool
}

// NewMaterializer binds the causal-demand surface. SummaryCommitment is checked
// here, where the summary first gains executable meaning, so a syntactically
// valid placeholder cannot govern generated detail.
func NewMaterializer(
	realm *SummonedRealm,
	implementers map[string]MaterializerImplementation,
	projections map[string]ProjectionImplementation,
	validateWrite func(string, any) error,
) (*Materializer, error) {
	if realm == nil {
		return nil, errors.New("materializer: no summoned realm")
	}
	if validateWrite == nil {
		return nil, errors.New("materializer: no authoritative value validator")
	}
	declared := realm.Realm()
	if err := declared.Materialization.TemporaryState.Sanctify(); err != nil {
		return nil, fmt.Errorf("materializer: temporary-state guard: %w", err)
	}
	materializer := &Materializer{
		regions:         make(map[string]spec.RegionSubstance),
		refinements:     make(map[spec.RegionID]spec.RefinementCommitment),
		implementers:    make(map[string]MaterializerImplementation),
		projections:     make(map[string]ProjectionImplementation),
		validateWrite:   validateWrite,
		catalog:         realm.Catalog(),
		genesisComplete: declared.Materialization.DeclaresGenesisComplete(),
	}
	for _, refinement := range declared.Materialization.Refinements {
		materializer.refinements[refinement.RegionID] = cloneRefinement(refinement)
		projection, installed := projections[refinement.Projection]
		if !installed || projection == nil {
			return nil, fmt.Errorf("materializer: projection %q is not callable", refinement.Projection)
		}
		materializer.projections[refinement.Projection] = projection
	}
	for _, region := range declared.Materialization.Regions {
		refinement, present := materializer.refinements[region.RegionID]
		if !present {
			return nil, fmt.Errorf("materializer: region %q has no refinement", region.RegionID)
		}
		commitment, err := SummaryCommitment(refinement)
		if err != nil {
			return nil, err
		}
		if region.SummaryHash != commitment {
			return nil, fmt.Errorf("materializer: region %q summary hash is %s, computed %s",
				region.RegionID, region.SummaryHash, commitment)
		}
		implementation, installed := implementers[region.Materializer]
		if !installed || implementation == nil {
			return nil, fmt.Errorf("materializer: implementation %q is not callable", region.Materializer)
		}
		materializer.implementers[region.Materializer] = implementation
		for _, path := range region.DemandPaths {
			canonical, err := spec.CanonicalAddress(path)
			if err != nil {
				return nil, fmt.Errorf("materializer: region %q demand path %q: %w", region.RegionID, path, err)
			}
			if _, claimed := materializer.regions[canonical]; claimed {
				return nil, fmt.Errorf("materializer: demand path %q belongs to more than one region", canonical)
			}
			materializer.regions[canonical] = cloneMaterializationRegion(region)
		}
	}
	return materializer, nil
}

// RegionFor reports the declared latent region behind one state read.
func (m *Materializer) RegionFor(path string) (spec.RegionSubstance, bool) {
	canonical, err := spec.CanonicalAddress(path)
	if err != nil {
		return spec.RegionSubstance{}, false
	}
	region, present := m.regions[canonical]
	return cloneMaterializationRegion(region), present
}

// Demand generates and proves detail for one missing causal read. The accepted
// Lot remains embedded in the later detail-commit event; this pure computation
// neither advances an entropy cursor nor mutates the region.
func (m *Materializer) Demand(
	path string,
	cause spec.EventID,
	moment spec.WorldMoment,
	inputCommitments []spec.Hash,
	lot spec.Lot,
) (MaterializationPlan, error) {
	// A world whose creation left nothing latent has no generator to run. A
	// demand reaching this far is a contradiction between the declaration and
	// the runtime, so it fails hard rather than refusing politely.
	if m.genesisComplete {
		return MaterializationPlan{}, fmt.Errorf(
			`materializer: path %q was demanded in a world declaring substance "genesis-complete"; `+
				`such a world generates nothing`, path)
	}
	canonical, err := spec.CanonicalAddress(path)
	if err != nil {
		return MaterializationPlan{}, fmt.Errorf("materializer: demanded path %q: %w", path, err)
	}
	region, declared := m.regions[canonical]
	if !declared {
		return MaterializationPlan{}, fmt.Errorf("materializer: no region declares demand path %q", canonical)
	}
	if cause == "" {
		return MaterializationPlan{}, errors.New("materializer: causal demand names no cause")
	}
	if len(inputCommitments) == 0 {
		return MaterializationPlan{}, errors.New("materializer: causal demand freezes no input commitment")
	}
	if err := lot.Sanctify(); err != nil {
		return MaterializationPlan{}, fmt.Errorf("materializer: entropy lot: %w", err)
	}
	if lot.Request.StreamID != region.EntropyStream {
		return MaterializationPlan{}, fmt.Errorf("materializer: region %q requires stream %q, not %q",
			region.RegionID, region.EntropyStream, lot.Request.StreamID)
	}
	generated, err := m.implementers[region.Materializer](MaterializationInvocation{
		Region: cloneMaterializationRegion(region), DemandCause: cause, Moment: moment,
		InputCommitment: append([]spec.Hash(nil), inputCommitments...), Lot: lot,
	})
	if err != nil {
		return MaterializationPlan{}, fmt.Errorf("%w: implementation %q: %v", ErrMaterializer, region.Materializer, err)
	}
	if generated.Temporary {
		return MaterializationPlan{}, errors.New("materializer: temporary state may not feed authoritative detail")
	}
	owned, err := ownFieldValues(generated.Values, m.catalog, true)
	if err != nil {
		return MaterializationPlan{}, err
	}
	expectedPaths := make([]string, 0, len(region.DemandPaths))
	for _, demand := range region.DemandPaths {
		path, _ := spec.CanonicalAddress(demand)
		expectedPaths = append(expectedPaths, path)
	}
	sort.Strings(expectedPaths)
	actualPaths := make([]string, 0, len(owned))
	for path := range owned {
		actualPaths = append(actualPaths, path)
	}
	sort.Strings(actualPaths)
	if !samePaths(expectedPaths, actualPaths) {
		return MaterializationPlan{}, fmt.Errorf("materializer: region %q returned a detail surface other than its demand paths",
			region.RegionID)
	}
	for _, path := range orderedValuePaths(owned) {
		value := owned[path]
		if err := m.validateWrite(path, value); err != nil {
			return MaterializationPlan{}, fmt.Errorf("materializer: detail at %s violates its declaration: %w", path, err)
		}
	}
	refinement := cloneRefinement(m.refinements[region.RegionID])
	projectionInput, err := ownDetail(owned)
	if err != nil {
		return MaterializationPlan{}, err
	}
	projected, err := m.projections[refinement.Projection](projectionInput)
	if err != nil {
		return MaterializationPlan{}, fmt.Errorf("materializer: projection %q: %w", refinement.Projection, err)
	}
	projected, err = ownDetail(projected)
	if err != nil {
		return MaterializationPlan{}, fmt.Errorf("materializer: projection %q returned unowned values: %w",
			refinement.Projection, err)
	}
	if err := proveSummary(refinement, projected); err != nil {
		return MaterializationPlan{}, err
	}
	detailHash, err := spec.CanonicalDigest(owned)
	if err != nil {
		return MaterializationPlan{}, fmt.Errorf("materializer: sealing detail: %w", err)
	}
	proofHash, err := refinementProof(region, refinement, detailHash, projected)
	if err != nil {
		return MaterializationPlan{}, err
	}
	return MaterializationPlan{
		Region: cloneMaterializationRegion(region), Refinement: cloneRefinement(refinement), DemandPath: canonical,
		DemandCause: cause, Moment: moment,
		InputCommitments: append([]spec.Hash(nil), inputCommitments...),
		Lot:              lot, Detail: owned, DetailHash: detailHash, RefinementProof: proofHash,
	}, nil
}

func cloneMaterializationRegion(region spec.RegionSubstance) spec.RegionSubstance {
	owned := region
	owned.DemandPaths = append([]string(nil), region.DemandPaths...)
	if region.CatchUpLaw != nil {
		law := *region.CatchUpLaw
		owned.CatchUpLaw = &law
	}
	return owned
}

func cloneRefinement(refinement spec.RefinementCommitment) spec.RefinementCommitment {
	owned := refinement
	owned.SummaryConstraints = append([]spec.SummaryConstraint(nil), refinement.SummaryConstraints...)
	for index := range owned.SummaryConstraints {
		original := refinement.SummaryConstraints[index]
		if original.Minimum != nil {
			value := *original.Minimum
			owned.SummaryConstraints[index].Minimum = &value
		}
		if original.Maximum != nil {
			value := *original.Maximum
			owned.SummaryConstraints[index].Maximum = &value
		}
		if original.Exact != nil {
			value := *original.Exact
			owned.SummaryConstraints[index].Exact = &value
		}
	}
	return owned
}

// SummaryCommitment seals the complete declared refinement surface. This is the
// implementation formula chosen for the closure round and pinned by goldens.
func SummaryCommitment(refinement spec.RefinementCommitment) (spec.Hash, error) {
	return spec.CanonicalDigest(map[string]any{
		"invariant":           refinement.Invariant,
		"projection":          refinement.Projection,
		"projection_version":  refinement.ProjectionVersion,
		"region_id":           string(refinement.RegionID),
		"summary_constraints": refinement.SummaryConstraints,
	})
}

func refinementProof(
	region spec.RegionSubstance,
	refinement spec.RefinementCommitment,
	detailHash spec.Hash,
	projected map[string]any,
) (spec.Hash, error) {
	return spec.CanonicalDigest(map[string]any{
		"detail_hash":        detailHash,
		"invariant":          refinement.Invariant,
		"projected_summary":  projected,
		"projection":         refinement.Projection,
		"projection_version": refinement.ProjectionVersion,
		"region_id":          string(region.RegionID),
		"summary_commitment": region.SummaryHash,
	})
}

func proveSummary(refinement spec.RefinementCommitment, projected map[string]any) error {
	for _, constraint := range refinement.SummaryConstraints {
		canonical, err := spec.CanonicalAddress(constraint.Path)
		if err != nil {
			return err
		}
		value, present := projected[canonical]
		if !present {
			return fmt.Errorf("materializer: projection omits summary path %q", canonical)
		}
		switch constraint.Kind {
		case "interval":
			integer, ok := materializationInt64(value)
			if !ok || constraint.Minimum == nil || constraint.Maximum == nil ||
				integer < *constraint.Minimum || integer > *constraint.Maximum {
				return fmt.Errorf("materializer: detail at %s does not imply interval summary", canonical)
			}
		case "exact":
			text, ok := value.(string)
			if !ok || constraint.Exact == nil || text != *constraint.Exact {
				return fmt.Errorf("materializer: detail at %s does not imply exact summary", canonical)
			}
		default:
			return fmt.Errorf("materializer: unknown summary constraint %q", constraint.Kind)
		}
	}
	return nil
}

func ownDetail(detail map[string]any) (map[string]any, error) {
	canonical := make(map[string]any, len(detail))
	for path, value := range detail {
		address, err := spec.CanonicalAddress(path)
		if err != nil {
			return nil, fmt.Errorf("materializer: output path %q: %w", path, err)
		}
		if _, duplicate := canonical[address]; duplicate {
			return nil, fmt.Errorf("materializer: output repeats canonical path %q", address)
		}
		owned, err := spec.CanonicalValue(value)
		if err != nil {
			return nil, fmt.Errorf("materializer: output at %s cannot be owned: %w", address, err)
		}
		canonical[address] = owned
	}
	return canonical, nil
}

func samePaths(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func materializationInt64(value any) (int64, bool) {
	switch number := value.(type) {
	case int64:
		return number, true
	case int:
		return int64(number), true
	default:
		return 0, false
	}
}
