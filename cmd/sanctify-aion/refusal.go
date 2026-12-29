package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

// hostDisagreements renders, in prose, every disagreement it can see between
// the executable names one scripture selects and what a host roster installs.
//
// A refusal has to be readable enough to act on, and the loader's own words
// stop at the first thing wrong. This says which kind, which implementation,
// which version, and which address, so that a host meeting a world for the
// first time learns where the two claims part.
//
// Three rules keep this an explanation and never a grant. It runs only after
// the loader has already refused. It returns sentences, never registrations, so
// nothing it produces can be installed. And where a roster offers nothing at
// all for a selected name, it says so and stops, rather than printing the entry
// a host would have to write: a gate that hands out the roster for the world it
// is checking is the echo the host registry exists to refuse.
//
// The report is deliberately partial. It compares only the declaration classes
// it knows how to read and stays quiet wherever it cannot canonicalise or
// cannot see. Silence here means this report has nothing to add. It never means
// the two agree — the loader's exact match is the only authority on that.
func hostDisagreements(scripture []byte, host genesis.HostRegistry) []string {
	// This checker is given no rulebook set. The roster it holds is an
	// implementation claim, not a book claim, and answering membership from
	// the compiled list would be a second counter. A present name is therefore
	// not judged here; the error says that membership stopped.
	realm, err := spec.DecodeRealm(scripture)
	if err != nil {
		if strings.Contains(err.Error(), "membership cannot be judged") {
			return []string{err.Error()}
		}
		return nil
	}

	var lines []string
	for _, selected := range selections(*realm) {
		installed, present := host.Binding(selected.kind, selected.implementation)
		if !present {
			lines = append(lines, fmt.Sprintf("no roster entry installs %s %q, selected by %s",
				selected.kind, selected.implementation, namedSites(selected.sites)))
			continue
		}
		if selected.versionKnown && installed.Version != selected.version {
			lines = append(lines, fmt.Sprintf(
				"%s %q: the scripture requires version %q; this roster installs %q",
				selected.kind, selected.implementation, selected.version, installed.Version))
		}
		if selected.surfaceKnown {
			lines = append(lines, surfaceDisagreements(selected, installed)...)
		}
	}
	return lines
}

// selection is one executable name a scripture chooses, gathered together with
// every declaration that chooses it.
type selection struct {
	kind           genesis.HostKind
	implementation string
	version        string
	versionKnown   bool
	surfaceKnown   bool
	reads          map[string]struct{}
	writes         map[string]struct{}
	sites          []string
}

type selectedName struct {
	kind           genesis.HostKind
	implementation string
}

func selections(realm spec.Realm) []selection {
	gathered := make(map[selectedName]*selection)
	choose := func(kind genesis.HostKind, implementation, version string, versionKnown bool,
		reads, writes []string, site string) {
		name := selectedName{kind: kind, implementation: implementation}
		chosen, met := gathered[name]
		if !met {
			chosen = &selection{
				kind: kind, implementation: implementation,
				version: version, versionKnown: versionKnown, surfaceKnown: true,
				reads: make(map[string]struct{}), writes: make(map[string]struct{}),
			}
			gathered[name] = chosen
		}
		// One installed implementation may serve several declarations, and its
		// contract is the union of their surfaces. Two declarations asking for
		// different versions of one name are a quarrel inside the scripture, so
		// this report then claims no version at all rather than picking one.
		if chosen.version != version || !versionKnown {
			chosen.versionKnown = false
		}
		chosen.sites = append(chosen.sites, site)
		if !canonicalise(chosen.reads, reads, true) || !canonicalise(chosen.writes, writes, false) {
			chosen.surfaceKnown = false
		}
	}

	for _, law := range realm.Laws.Laws {
		choose(genesis.HostLaw, law.Implementation, law.Version, true,
			law.Reads, law.Writes, fmt.Sprintf("law %q", law.LawID))
	}
	for _, region := range realm.Materialization.Regions {
		choose(genesis.HostMaterializer, region.Materializer, region.Version, true,
			nil, region.DemandPaths, fmt.Sprintf("region %q", region.RegionID))
	}
	for _, refinement := range realm.Materialization.Refinements {
		reads := make([]string, 0, len(refinement.SummaryConstraints))
		for _, constraint := range refinement.SummaryConstraints {
			reads = append(reads, constraint.Path)
		}
		choose(genesis.HostProjection, refinement.Projection, refinement.ProjectionVersion, true,
			reads, nil, fmt.Sprintf("the refinement of region %q", refinement.RegionID))
	}
	for _, profile := range realm.Observation.Profiles {
		for _, field := range profile.Fields {
			version, known := suffixVersion(field.Transform)
			choose(genesis.HostTransform, field.Transform, version, known,
				[]string{field.SourcePath}, nil,
				fmt.Sprintf("gaze profile %q field %q", profile.ProfileID, field.Name))
		}
	}

	ordered := make([]selection, 0, len(gathered))
	for _, chosen := range gathered {
		sort.Strings(chosen.sites)
		chosen.sites = withoutRepetition(chosen.sites)
		ordered = append(ordered, *chosen)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].kind != ordered[j].kind {
			return ordered[i].kind < ordered[j].kind
		}
		return ordered[i].implementation < ordered[j].implementation
	})
	return ordered
}

func surfaceDisagreements(selected selection, installed genesis.HostBinding) []string {
	var lines []string
	for _, face := range []struct {
		name      string
		reached   map[string]struct{}
		installed []string
	}{
		{"read", selected.reads, installed.Reads},
		{"write", selected.writes, installed.Writes},
	} {
		offered := make(map[string]struct{}, len(face.installed))
		for _, address := range face.installed {
			offered[address] = struct{}{}
		}
		for _, address := range sortedAddresses(face.reached) {
			if _, found := offered[address]; !found {
				lines = append(lines, fmt.Sprintf(
					"%s %q: the scripture reaches %s address %q, which this roster does not install",
					selected.kind, selected.implementation, face.name, address))
			}
		}
		for _, address := range face.installed {
			if _, found := face.reached[address]; !found {
				lines = append(lines, fmt.Sprintf(
					"%s %q: this roster installs %s address %q, which the scripture does not reach",
					selected.kind, selected.implementation, face.name, address))
			}
		}
	}
	return lines
}

// canonicalise folds one declared surface into the set being compared, in the
// spelling the registry stores, so that a law writing `field.battle` and a
// roster installing `entities.field.battle` are not reported as two places. The
// world's clock is a read a law may name and is not an address, so it is kept
// exactly where the registry keeps it. An address that will not canonicalise is
// a wound the loader reports on its own; this returns false so that the surface
// is left uncompared rather than half compared.
func canonicalise(into map[string]struct{}, declared []string, permitWorldTime bool) bool {
	for _, path := range declared {
		if path == "world.time" && permitWorldTime {
			into[path] = struct{}{}
			continue
		}
		canonical, err := spec.CanonicalAddress(path)
		if err != nil {
			return false
		}
		into[canonical] = struct{}{}
	}
	return true
}

// suffixVersion reads the version an observation transform carries inside its
// own name, as v0.1 declarations write it. A name that carries none is left
// unclaimed rather than guessed at.
func suffixVersion(implementation string) (string, bool) {
	marker := strings.LastIndex(implementation, "-v")
	if marker < 0 || marker+2 == len(implementation) {
		return "", false
	}
	major, err := strconv.ParseUint(implementation[marker+2:], 10, 32)
	if err != nil || major == 0 {
		return "", false
	}
	return fmt.Sprintf("%d.0.0", major), true
}

// namedSites renders where a scripture asks for one implementation. A world may
// select a single transform from every profile it declares, and a refusal that
// recites all sixty of them is a refusal nobody reads, so the sentence names a
// few and counts the rest.
func namedSites(sites []string) string {
	const named = 3
	if len(sites) <= named {
		return strings.Join(sites, " and ")
	}
	return fmt.Sprintf("%s and %d further declarations",
		strings.Join(sites[:named], " and "), len(sites)-named)
}

func sortedAddresses(set map[string]struct{}) []string {
	ordered := make([]string, 0, len(set))
	for address := range set {
		ordered = append(ordered, address)
	}
	sort.Strings(ordered)
	return ordered
}

func withoutRepetition(sorted []string) []string {
	kept := sorted[:0]
	for index, value := range sorted {
		if index > 0 && value == sorted[index-1] {
			continue
		}
		kept = append(kept, value)
	}
	return kept
}
