package scaleprofile

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/origin-realm/origin/genesis"
	parent "github.com/origin-realm/origin/hosts/hosted-values"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

const Book = "hosted-scale-profile"
const ProfileKind spec.ValueKind = "scale-profile-v1"
const GridKind spec.ValueKind = "scale-grid-v1"
const Run spec.RunID = "run-scale-profile"
const Keeper = parent.Keeper
const lawName = "scaleprofile.count"
const lawID spec.LawID = "law.sample-count"
const materialName = "scaleprofile.materialize"
const projectionName = "scaleprofile.summary"
const transformName = "scaleprofile.identity-v1"

//go:embed contracts/profile-v1.md
var profileContract []byte

//go:embed contracts/grid-v1.md
var gridContract []byte

func Descriptor() *spec.ValuesDescriptor {
	return &spec.ValuesDescriptor{ABI: spec.ValuesABIOwnedCanonicalJSON, Readers: []spec.ValueReaderContract{
		{Kind: GridKind, Implementation: "scaleprofile.read-grid", Version: "1.0.0", ContractDigest: spec.DigestOf(gridContract)},
		{Kind: ProfileKind, Implementation: "scaleprofile.read-profile", Version: "1.0.0", ContractDigest: spec.DigestOf(profileContract)},
	}}
}
func Readers() []genesis.HostValueReader {
	d := Descriptor()
	return []genesis.HostValueReader{
		{Book: Book, Contract: d.Readers[0], Read: func(raw json.RawMessage) error { _, err := ParseGrid(raw); return err }},
		{Book: Book, Contract: d.Readers[1], Read: func(raw json.RawMessage) error { _, err := ParseProfile(raw); return err }},
	}
}

// ExampleProfile is a proposed finite synthetic sampling task, not a physical model.
func ExampleProfile(spaceStep, timeStep string) (Profile, error) {
	e, err := SI("10", "1", "m")
	if err != nil {
		return Profile{}, err
	}
	t, err := SI("10", "1", "s")
	if err != nil {
		return Profile{}, err
	}
	s, err := SI(spaceStep, "1", "m")
	if err != nil {
		return Profile{}, err
	}
	u, err := SI(timeStep, "1", "s")
	if err != nil {
		return Profile{}, err
	}
	return Profile{e, s, t, u, MaxDetailBytes}, nil
}

// Realm returns a new authored declaration. The parent's fresh value is only
// a construction template; no parent function, contract or fixture is changed.
func Realm(p Profile) (spec.Realm, error) {
	b, err := prepare(p)
	if err != nil {
		return spec.Realm{}, err
	}
	r := parent.Realm()
	r.Identity.AionID = "hosted.values.scaleprofile"
	r.Identity.Name = "Quantified Sampling Profile"
	r.Identity.Rulebook = Book
	r.Identity.RulebookBinding.Surface = []string{"scale-profile", "sample-grid"}
	r.Identity.RulebookBinding.Values = Descriptor()
	profile, err := wire(p)
	if err != nil {
		return spec.Realm{}, err
	}
	defaultGrid, err := wire(Grid{spec.ZeroDigest, 1, 1, []int64{1}})
	if err != nil {
		return spec.Realm{}, err
	}
	r.Ontology.Components = r.Ontology.Components[:3]
	r.Ontology.Components = append(r.Ontology.Components,
		spec.ComponentDeclaration{ComponentID: "scale-profile", Kind: ProfileKind, Default: profile},
		spec.ComponentDeclaration{ComponentID: "scale-grid", Kind: GridKind, Default: defaultGrid},
		spec.ComponentDeclaration{ComponentID: "sample-count", Kind: spec.ValueInt, Default: json.RawMessage("0")})
	r.Ontology.Archetypes[0].Required = []spec.ComponentID{"location", "life-state", "counter", "scale-profile"}
	delete(r.Genesis.InitialEntities[0].Components, "atoms")
	delete(r.Genesis.InitialEntities[0].Components, "color")
	r.Genesis.InitialEntities[0].Components["scale-profile"] = profile
	v := r.Verbs.Verbs[0]
	v.VerbID = "sample-count"
	v.Arguments = nil
	v.GoverningLaw = lawID
	v.Capability = "act.sample-count"
	r.Verbs.Verbs = []spec.VerbDeclaration{v}
	l := r.Laws.Laws[0]
	l.LawID = lawID
	l.Implementation = lawName
	l.Governs = []spec.VerbID{v.VerbID}
	l.Reads = []string{ProfilePath, GridPath}
	l.Writes = []string{ResultPath}
	l.Effects = []spec.Effect{{Op: "set", Path: ResultPath, Value: json.RawMessage(`{"from":"scaleprofile.count"}`)}}
	r.Laws.Laws = []spec.LawDeclaration{l}
	r.Time.LawEpochs[0].LawVersions = map[spec.LawID]string{lawID: "1.0.0"}
	r.Dynamics.Chance = ""
	r.Dynamics.EntropyStreams = []spec.EntropyStreamDeclaration{{StreamID: "scale-grid", Algorithm: "sha256-counter-v1", Budget: 128, Domain: "scale-grid", Distribution: "uniform-inclusive-int64-v1", Minimum: 1, Maximum: 1}}
	r.Dynamics.Drivers[0].Emits = v.VerbID
	r.Observation.Profiles[0].Fields = r.Observation.Profiles[0].Fields[:1]
	r.Observation.Profiles[0].Fields[0].Transform = transformName
	n := b.shape.Count
	ref := spec.RefinementCommitment{RegionID: "samples", Invariant: "detail-implies-summary-v1", Projection: projectionName, ProjectionVersion: "1.0.0", SummaryConstraints: []spec.SummaryConstraint{{Path: SummaryPath, Kind: "interval", Minimum: &n, Maximum: &n}}}
	hash, err := genesis.SummaryCommitment(ref)
	if err != nil {
		return spec.Realm{}, err
	}
	r.Materialization.Substance = ""
	r.Materialization.Refinements = []spec.RefinementCommitment{ref}
	r.Materialization.Regions = []spec.RegionSubstance{{RegionID: "samples", InitialTier: spec.TierLatent, CommitmentStatus: spec.CommitmentSummary, SummaryHash: hash, Materializer: materialName, Version: "1.0.0", EntropyStream: "scale-grid", DemandPaths: []string{GridPath, SummaryPath}}}
	return r, nil
}

func Host() (genesis.HostRegistry, error) {
	bindings := []genesis.HostBinding{
		{Kind: genesis.HostLaw, Implementation: lawName, Version: "1.0.0", Reads: []string{ProfilePath, GridPath}, Writes: []string{ResultPath}},
		{Kind: genesis.HostTransform, Implementation: transformName, Version: "1.0.0", Reads: []string{ResultPath}},
		{Kind: genesis.HostMaterializer, Implementation: materialName, Version: "1.0.0", Writes: []string{GridPath, SummaryPath}},
		{Kind: genesis.HostProjection, Implementation: projectionName, Version: "1.0.0", Reads: []string{SummaryPath}},
	}
	book := genesis.HostBook{Name: Book, Version: "1.0.0", Surface: []string{"scale-profile", "sample-grid"}, Values: Descriptor()}
	return genesis.SealAuthoredHost(bindings, book)
}

func Scripture(p Profile) ([]byte, error) {
	r, err := Realm(p)
	if err != nil {
		return nil, err
	}
	return parent.Scripture(r)
}
func Admit(scripture []byte) (*genesis.SummonedRealm, error) {
	h, err := Host()
	if err != nil {
		return nil, err
	}
	return genesis.SummonRealmWithValues(scripture, h, Readers()...)
}

func immutableDeclarations(r spec.Realm) error {
	check := func(path string) error {
		canonical, err := spec.CanonicalAddress(path)
		if err != nil {
			return err
		}
		if canonical == ProfilePath || strings.HasSuffix(canonical, ".scale-profile") {
			return errors.New("sealed profile may not be written or materialized")
		}
		return nil
	}
	for _, law := range r.Laws.Laws {
		for _, path := range law.Writes {
			if err := check(path); err != nil {
				return err
			}
		}
		for _, effect := range law.Effects {
			if err := check(effect.Path); err != nil {
				return err
			}
		}
	}
	for _, region := range r.Materialization.Regions {
		for _, path := range region.DemandPaths {
			if err := check(path); err != nil {
				return err
			}
		}
	}
	return nil
}

// Bindings derives every captured authority from admitted owned declarations.
// It accepts only this author's exact world shape, not arbitrary host worlds.
func Bindings(admitted *genesis.SummonedRealm) (kernel.RuntimeBindings, error) {
	if admitted == nil {
		return kernel.RuntimeBindings{}, errors.New("no admitted realm")
	}
	r := admitted.Realm()
	if err := immutableDeclarations(r); err != nil {
		return kernel.RuntimeBindings{}, err
	}
	var raw json.RawMessage
	for _, entity := range r.Genesis.InitialEntities {
		if entity.EntityID == "warden" {
			raw = entity.Components["scale-profile"]
		}
	}
	p, err := ParseProfile(raw)
	if err != nil {
		return kernel.RuntimeBindings{}, err
	}
	b, err := prepare(p)
	if err != nil {
		return kernel.RuntimeBindings{}, err
	}
	expected, err := Scripture(p)
	if err != nil {
		return kernel.RuntimeBindings{}, err
	}
	// This is our own freshly sealed construction, not another admission.
	// DecodeRealm without its value context would correctly refuse new kinds.
	var declared spec.Realm
	if err = json.Unmarshal(expected, &declared); err != nil {
		return kernel.RuntimeBindings{}, err
	}
	if declared.Identity.ContentHash != admitted.ContentHash() {
		return kernel.RuntimeBindings{}, errors.New("admitted world differs from the author contract")
	}
	regionHash, err := spec.CanonicalDigest(r.Materialization.Regions[0])
	if err != nil {
		return kernel.RuntimeBindings{}, err
	}
	return boundCallbacks(b, admitted.ContentHash(), regionHash), nil
}

func boundCallbacks(b prepared, seal, regionHash spec.Hash) kernel.RuntimeBindings {
	material := func(inv genesis.MaterializationInvocation) (genesis.GeneratedDetail, error) {
		if len(inv.InputCommitment) != 3 || inv.InputCommitment[0] != seal {
			return genesis.GeneratedDetail{}, errors.New("first commitment does not name the bound realm")
		}
		h, err := spec.CanonicalDigest(inv.Region)
		if err != nil || h != regionHash {
			return genesis.GeneratedDetail{}, errors.New("wrong bound region contract")
		}
		cells := make([]int64, int(b.shape.Count))
		for i := range cells {
			cells[i] = 1
		}
		detail := detailValue(Grid{b.id, b.shape.Space, b.shape.Time, cells})
		if _, err := b.validateDetail(detail); err != nil {
			return genesis.GeneratedDetail{}, err
		}
		return genesis.GeneratedDetail{Values: detail}, nil
	}
	project := func(detail map[string]any) (map[string]any, error) {
		g, err := b.validateDetail(detail)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", genesis.ErrMaterializer, err)
		}
		return map[string]any{SummaryPath: int64(len(g.Cells))}, nil
	}
	law := func(inv genesis.LawInvocation) (genesis.LawImplementationResult, error) {
		raw, err := spec.CanonicalBytes(inv.Reads[ProfilePath])
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		p, err := ParseProfile(raw)
		if err != nil || p != b.profile {
			return genesis.LawImplementationResult{}, errors.New("authoritative profile changed")
		}
		gridRaw, err := spec.CanonicalBytes(inv.Reads[GridPath])
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		actualGrid, err := ParseGrid(gridRaw)
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		g, err := b.validateDetail(detailValue(actualGrid))
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		return genesis.LawImplementationResult{Values: map[string]any{ResultPath: int64(len(g.Cells))}}, nil
	}
	return kernel.RuntimeBindings{Laws: map[string]genesis.LawImplementation{lawName: law}, Materializers: map[string]genesis.MaterializerImplementation{materialName: material}, Projections: map[string]genesis.ProjectionImplementation{projectionName: project}, Transforms: map[string]genesis.ObservationTransform{transformName: func(inv genesis.ObservationInvocation) (any, error) { return inv.Value, nil }}}
}

func Prayer(moment spec.WorldMoment) spec.Prayer {
	p, _ := parent.Prayer(moment, json.RawMessage(`{"left":{"h":1},"right":{"h":1}}`), json.RawMessage(`[0,0,0]`), "set")
	p.RunID = Run
	p.VerbID = "sample-count"
	p.Payload = json.RawMessage(`{}`)
	return p
}
