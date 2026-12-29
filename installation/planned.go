package installation

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"

	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
)

// PlannedOptions controls one invocation without changing the installed plan.
type PlannedOptions struct {
	// CompletedCut is an absolute completed phase target per domain, capped
	// by its planned limit. Zero uses each domain's planned limit.
	CompletedCut int
	// ExpectedCuts, if supplied, must name every domain's externally retained
	// cut. A differing local cut refuses before the first domain advances.
	// Without it a verified local cut is accepted, not proof against rollback.
	ExpectedCuts map[string]supervision.OperatorCut
}

type PlannedDomainResult struct {
	Instance        string                  `json:"instance"`
	CompletedPhases int                     `json:"completed_phases"`
	NewPhases       int                     `json:"new_phases"`
	Cut             supervision.OperatorCut `json:"cut"`
}

type PlannedResult struct {
	ManifestDigest spec.Hash             `json:"manifest_digest"`
	Domains        []PlannedDomainResult `json:"domains"`
}

type PlannedDomainInspection struct {
	Instance string                   `json:"instance"`
	Cut      *supervision.OperatorCut `json:"cut,omitempty"`
	Evidence supervision.Inspection   `json:"evidence"`
}

type PlannedInspection struct {
	ManifestDigest spec.Hash                 `json:"manifest_digest"`
	Domains        []PlannedDomainInspection `json:"domains"`
}

// RunPlanned creates or continues a bound installation. All static
// preflight, manifest validation and domain cut checks precede advancement.
// A multi-domain run is ordered, not atomic. On error, inspect the installation
// before retrying: an earlier domain or part of the current one may have changed.
func (catalog InstallationCatalog) RunPlanned(ctx context.Context, directory string, document []byte, options PlannedOptions) (result PlannedResult, err error) {
	directory, err = target(ctx, directory)
	if err != nil {
		return result, err
	}
	if options.CompletedCut < 0 || options.CompletedCut > supervision.MaximumPhases {
		return result, fmt.Errorf("%w: completed cut", supervision.ErrInvalid)
	}
	plan, err := catalog.resolve(document)
	if err != nil {
		return result, err
	}
	expectations := maps.Clone(options.ExpectedCuts)
	if err := checkExpectedCuts(plan, expectations); err != nil {
		return result, err
	}
	providers, err := plan.providers()
	if err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	owner, err := acquireInstallation(directory, expectations == nil)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, owner.release()) }()
	fresh, err := prepareInstallation(directory, plan, expectations == nil)
	if err != nil {
		return result, err
	}
	if fresh {
		if err := initialize(ctx, directory, plan); err != nil {
			return result, err
		}
	}
	inspected, err := inspectUnderOwner(ctx, directory, plan, owner, supervision.OperatorAccess{})
	if err != nil {
		return result, err
	}
	for _, domain := range inspected.Domains {
		if expectations != nil && expectations[domain.Instance] != *domain.Cut {
			return result, fmt.Errorf("%w: domain %q differs from retained cut", supervision.ErrConflict, domain.Instance)
		}
	}
	result.ManifestDigest = plan.report.ManifestDigest
	for index, domain := range plan.domains {
		if err := checkManifest(directory, plan, owner); err != nil {
			return result, err
		}
		current, err := domain.advance(ctx, directory, *inspected.Domains[index].Cut, options.CompletedCut, providers[index])
		if current.Cut.OperationalRevision != 0 {
			result.Domains = append(result.Domains, current)
		}
		if err != nil {
			return result, fmt.Errorf("domain %q: %w", domain.plan.Instance, err)
		}
	}
	return result, checkManifest(directory, plan, owner)
}

// InspectPlanned checks the manifest then uses public supervision inspection
// under local custody. It never constructs providers or advances a host.
// An unaudited domain has no Cut. A cut reports a captured local state, not
// an independent attestation or a reservation of the next turn.
func (catalog InstallationCatalog) InspectPlanned(ctx context.Context, directory string, document []byte, access supervision.OperatorAccess) (result PlannedInspection, err error) {
	directory, err = target(ctx, directory)
	if err != nil {
		return result, err
	}
	if access.IncludePrivate && !access.TrustedOperator {
		return result, supervision.ErrInvalid
	}
	plan, err := catalog.resolve(document)
	if err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	owner, err := acquireInstallation(directory, false)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, owner.release()) }()
	return inspectUnderOwner(ctx, directory, plan, owner, access)
}

func target(ctx context.Context, directory string) (string, error) {
	if ctx == nil || directory == "" {
		return "", supervision.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return filepath.Abs(directory)
}

func checkExpectedCuts(plan resolvedPlan, expected map[string]supervision.OperatorCut) error {
	if expected == nil {
		return nil
	}
	if len(expected) != len(plan.domains) {
		return fmt.Errorf("%w: expected cuts must name every domain", supervision.ErrInvalid)
	}
	for _, domain := range plan.domains {
		cut := expected[domain.plan.Instance]
		if cut.OperationalRevision == 0 || cut.History.Count < 1 || cut.History.Digest == "" || cut.History.LastEventID == "" {
			return fmt.Errorf("%w: incomplete expected cut for %q", supervision.ErrInvalid, domain.plan.Instance)
		}
	}
	return nil
}

func (plan resolvedPlan) providers() ([]map[spec.SelfID]oracle.Oracle, error) {
	providers := make([]map[spec.SelfID]oracle.Oracle, 0, len(plan.domains))
	for _, domain := range plan.domains {
		placement := make(map[spec.SelfID]oracle.Oracle, len(domain.residents))
		for _, self := range domain.residents {
			provider := domain.offer.Provider(self)
			if nilProvider(provider) {
				return nil, fmt.Errorf("%w: domain %q supplied no provider for %q", supervision.ErrInvalid, domain.plan.Instance, self)
			}
			placement[self] = provider
		}
		providers = append(providers, placement)
	}
	return providers, nil
}

// Reject typed nils as supervision itself does before a provider entry.
func nilProvider(provider oracle.Oracle) bool {
	if provider == nil {
		return true
	}
	value := reflect.ValueOf(provider)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func initialize(ctx context.Context, directory string, plan resolvedPlan) error {
	for _, domain := range plan.domains {
		session, err := domain.binding.Create(ctx, filepath.Join(directory, domain.plan.Instance))
		if err != nil {
			return fmt.Errorf("create %q: %w", domain.plan.Instance, err)
		}
		if err := session.Close(); err != nil {
			return fmt.Errorf("close new domain %q: %w", domain.plan.Instance, err)
		}
	}
	return os.Remove(filepath.Join(directory, creatingName))
}

func checkManifest(directory string, plan resolvedPlan, owner installationOwner) error {
	if err := owner.check(); err != nil {
		return err
	}
	if err := checkInitialized(directory); err != nil {
		return err
	}
	return matchManifest(filepath.Join(directory, manifestName), plan.manifest)
}

func inspectUnderOwner(ctx context.Context, directory string, plan resolvedPlan, owner installationOwner, access supervision.OperatorAccess) (result PlannedInspection, err error) {
	if err := checkManifest(directory, plan, owner); err != nil {
		return result, err
	}
	if err := checkLayout(directory, plan); err != nil {
		return result, err
	}
	result.ManifestDigest = plan.report.ManifestDigest
	for _, domain := range plan.domains {
		name := domain.plan.Instance
		view, inspectErr := domain.binding.Inspect(ctx, filepath.Join(directory, name), access)
		report := PlannedDomainInspection{Instance: name, Evidence: view}
		if inspectErr == nil && view.WorldPrefixVerified && view.OperationsConsistent && len(view.Unknowns) == 0 {
			cut := supervision.OperatorCut{OperationalRevision: view.Revision, History: view.StoredWorldPrefix}
			if view.Services != nil {
				cut.ServiceRevision = view.Services.Revision
			}
			report.Cut = &cut
		} else {
			if inspectErr == nil {
				inspectErr = supervision.ErrHeld
			}
			err = errors.Join(err, fmt.Errorf("inspect %q: %w", name, inspectErr))
		}
		result.Domains = append(result.Domains, report)
		if stop := ctx.Err(); stop != nil {
			return result, errors.Join(err, stop)
		}
	}
	return result, errors.Join(err, checkManifest(directory, plan, owner))
}

// Refuse missing domains, unexpected root entries and accidental carrier
// aliasing before invoking the inspector. Supervision checks the actual
// journal schema and takes each store's OWNER independently.
func checkLayout(directory string, plan resolvedPlan) error {
	known := map[string]bool{manifestName: true, ownerName: true}
	var files []os.FileInfo
	for _, domain := range plan.domains {
		name := domain.plan.Instance
		known[name] = true
		path := filepath.Join(directory, name)
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: domain %q is not an ordinary directory: %v", supervision.ErrConflict, name, err)
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			file, err := os.Lstat(filepath.Join(path, entry.Name()))
			if err != nil || !file.Mode().IsRegular() {
				return fmt.Errorf("%w: non-regular carrier in %q: %s (%v)", supervision.ErrConflict, name, entry.Name(), err)
			}
			for _, previous := range files {
				if os.SameFile(file, previous) {
					return fmt.Errorf("%w: aliased carrier in %q: %s", supervision.ErrConflict, name, entry.Name())
				}
			}
			files = append(files, file)
		}
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !known[entry.Name()] {
			return fmt.Errorf("%w: unexpected installation entry %q", supervision.ErrConflict, entry.Name())
		}
	}
	return nil
}

func (domain resolvedDomain) advance(ctx context.Context, directory string, cut supervision.OperatorCut, target int, providers map[spec.SelfID]oracle.Oracle) (result PlannedDomainResult, err error) {
	// Resume rechecks the chosen audit cut inside the actual OWNER interval.
	session, err := domain.binding.Resume(ctx, filepath.Join(directory, domain.plan.Instance), cut)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, session.Close()) }()
	status, err := session.Status()
	if err != nil {
		return result, err
	}
	result = PlannedDomainResult{Instance: domain.plan.Instance, CompletedPhases: status.CompletedPhases, Cut: status.Cut}
	if target == 0 || target > domain.plan.PhaseLimit {
		target = domain.plan.PhaseLimit
	}
	if remaining := target - status.CompletedPhases; remaining > 0 {
		progress, err := session.Advance(ctx, remaining, providers)
		if progress.After.OperationalRevision != 0 {
			result.Cut = progress.After
		}
		result.NewPhases = progress.Completed
		result.CompletedPhases += progress.Completed
		if err != nil {
			return result, err
		}
		if result.CompletedPhases != target {
			return result, fmt.Errorf("%w: stopped at phase %d (%s), before target %d", supervision.ErrHeld, result.CompletedPhases, progress.Stop, target)
		}
	}
	return result, nil
}
