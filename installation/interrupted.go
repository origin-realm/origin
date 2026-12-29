package installation

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
)

// RunPlannedWithRetainedCuts runs an existing installation against independently
// saved ExpectedCuts. It returns no extra cuts on success. On failure it always
// returns the original result and error. It may also return a complete cut map
// assembled from those independent cuts and changes reported by this run, but
// only if a separate inspection corroborates every cut. Inspection contributes
// no values and does not make another run safe or authorized.
func (catalog InstallationCatalog) RunPlannedWithRetainedCuts(ctx context.Context, directory string, document []byte, options PlannedOptions) (PlannedResult, map[string]supervision.OperatorCut, error) {
	if options.ExpectedCuts == nil {
		return PlannedResult{}, nil, fmt.Errorf("%w: independently retained cuts are required", supervision.ErrInvalid)
	}
	options.ExpectedCuts = maps.Clone(options.ExpectedCuts)
	// Use the same absolute target even if resolving the plan changes the
	// process's working directory.
	directory, err := target(ctx, directory)
	if err != nil {
		return PlannedResult{}, nil, err
	}
	result, runErr := catalog.RunPlanned(ctx, directory, document, options)
	if runErr == nil || errors.Is(runErr, supervision.ErrConflict) || errors.Is(runErr, supervision.ErrUnknown) {
		return result, nil, runErr
	}
	candidate := candidateRetainedCuts(options.ExpectedCuts, result)
	if candidate == nil {
		return result, nil, runErr
	}
	inspected, inspectErr := catalog.InspectPlanned(ctx, directory, document, supervision.OperatorAccess{})
	if inspectErr != nil || !retainedCutsMatch(candidate, result, inspected) {
		return result, nil, runErr
	}
	return result, candidate, runErr
}

// Build only from the independent baseline and results reported by this run.
// RunPlanned does not return a manifest until all initial cut checks pass.
func candidateRetainedCuts(expected map[string]supervision.OperatorCut, result PlannedResult) map[string]supervision.OperatorCut {
	if !validRetainedManifest(result.ManifestDigest) || len(result.Domains) == 0 || len(result.Domains) > len(expected) {
		return nil
	}
	for instance, cut := range expected {
		if !validInstance(instance) || !completeRetainedCut(cut) {
			return nil
		}
	}
	candidate := maps.Clone(expected)
	seen := make(map[string]bool, len(result.Domains))
	changed := false
	for _, domain := range result.Domains {
		prior, exists := expected[domain.Instance]
		if !exists || seen[domain.Instance] || !retainedCutFollows(prior, domain.Cut) {
			return nil
		}
		seen[domain.Instance] = true
		candidate[domain.Instance] = domain.Cut
		changed = changed || domain.Cut != prior
	}
	if !changed {
		return nil
	}
	return candidate
}

func validRetainedManifest(digest spec.Hash) bool {
	body, ok := strings.CutPrefix(string(digest), "sha256:")
	if !ok || len(body) != 64 {
		return false
	}
	for _, digit := range body {
		if !(digit >= '0' && digit <= '9') && !(digit >= 'a' && digit <= 'f') {
			return false
		}
	}
	return true
}

func completeRetainedCut(cut supervision.OperatorCut) bool {
	return cut.OperationalRevision != 0 && cut.History.Count > 0 && cut.History.Digest != "" && cut.History.LastEventID != ""
}

func retainedCutFollows(before, after supervision.OperatorCut) bool {
	if !completeRetainedCut(after) || after.OperationalRevision < before.OperationalRevision ||
		after.ServiceRevision < before.ServiceRevision || after.History.Count < before.History.Count {
		return false
	}
	if after.History.Count == before.History.Count {
		return after.History == before.History
	}
	return after.OperationalRevision > before.OperationalRevision &&
		after.History.Digest != before.History.Digest && after.History.LastEventID != before.History.LastEventID
}

// Inspection is a veto only. The bound manifest fixes domain order, so a
// reported prefix must agree in order as well as in value.
func retainedCutsMatch(candidate map[string]supervision.OperatorCut, result PlannedResult, inspected PlannedInspection) bool {
	if !validRetainedManifest(result.ManifestDigest) || inspected.ManifestDigest != result.ManifestDigest ||
		len(inspected.Domains) != len(candidate) || len(result.Domains) == 0 || len(result.Domains) > len(inspected.Domains) {
		return false
	}
	seen := make(map[string]bool, len(inspected.Domains))
	for index, domain := range inspected.Domains {
		cut, exists := candidate[domain.Instance]
		if !exists || seen[domain.Instance] || !auditsRetainedCut(domain, cut) {
			return false
		}
		seen[domain.Instance] = true
		if index < len(result.Domains) {
			reported := result.Domains[index]
			if reported.Instance != domain.Instance || reported.Cut != cut {
				return false
			}
		}
	}
	return true
}

func auditsRetainedCut(domain PlannedDomainInspection, cut supervision.OperatorCut) bool {
	evidence := domain.Evidence
	if domain.Cut == nil || *domain.Cut != cut ||
		!evidence.WorldPrefixVerified || !evidence.OperationsConsistent || len(evidence.Unknowns) != 0 {
		return false
	}
	for _, phase := range evidence.Phases {
		if phase.Hold != "" || phase.Status == supervision.PhaseHeld {
			return false
		}
	}
	return true
}
