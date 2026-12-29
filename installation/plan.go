// Package installation binds declarative plans to caller-compiled resident
// offers and drives them through the public supervision operator.
package installation

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
)

// InstallationPlanFormat identifies the supported plan document format.
const InstallationPlanFormat = "origin-resident-installation/1"

const (
	maxPlanBytes = 1 << 20
	maxDomains   = 32
)

// InstallationPlan selects compiled offers. It cannot supply code or world law.
type InstallationPlan struct {
	Format  string          `json:"format"`
	Domains []PlannedDomain `json:"domains"`
}

// PlannedDomain names one local instance, run, compiled tuple and phase limit.
type PlannedDomain struct {
	Instance        string     `json:"instance"`
	RunID           spec.RunID `json:"run_id"`
	World           string     `json:"world"`
	ResidentProfile string     `json:"resident_profile"`
	DeviceProfile   string     `json:"device_profile"`
	PhaseLimit      int        `json:"phase_limit"`
}

type offerKey struct{ world, residents, device string }

func (domain PlannedDomain) key() offerKey {
	return offerKey{domain.World, domain.ResidentProfile, domain.DeviceProfile}
}

// InstallationOffer is trusted Go; no part of the plan can register an offer.
// Version is the author's compatibility declaration. Change it when behavior
// changes, even if the structural configuration and world seal do not.
type InstallationOffer struct {
	World           string
	ResidentProfile string
	DeviceProfile   string
	Version         string
	MinimumPhases   int
	MaximumPhases   int
	// Assemble must return a fresh hosted realm and its static supervision
	// configuration. The plan supplies RunID and PhaseLimit. The function is
	// called by Explain, Run and Inspect; it must not open stores or devices.
	Assemble func() (*kernel.HostedRealm, supervision.Config, error)
	// Provider constructs a fresh device for one resident placement in Run.
	// Its factory must not activate the device; supervision calls its methods.
	Provider func(spec.SelfID) oracle.Oracle
}

// InstallationCatalog is immutable once constructed; its zero value is empty.
type InstallationCatalog struct {
	offers map[offerKey]InstallationOffer
}

// NewInstallationCatalog copies and validates offers without calling factories.
// It copies function values, not their captured state, and cannot prove factory
// freshness, determinism, provider behavior, or the identity of executable code.
func NewInstallationCatalog(offers ...InstallationOffer) (InstallationCatalog, error) {
	catalog := InstallationCatalog{offers: make(map[offerKey]InstallationOffer, len(offers))}
	for _, offer := range offers {
		if offer.World == "" || offer.ResidentProfile == "" || offer.DeviceProfile == "" || offer.Version == "" ||
			offer.MinimumPhases < 1 || offer.MaximumPhases < offer.MinimumPhases || offer.MaximumPhases > supervision.MaximumPhases ||
			offer.Assemble == nil || offer.Provider == nil {
			return InstallationCatalog{}, fmt.Errorf("%w: incomplete or out-of-range installation offer", supervision.ErrInvalid)
		}
		key := offerKey{offer.World, offer.ResidentProfile, offer.DeviceProfile}
		if _, duplicate := catalog.offers[key]; duplicate {
			return InstallationCatalog{}, fmt.Errorf("%w: duplicate offer %q/%q/%q", supervision.ErrConflict, key.world, key.residents, key.device)
		}
		catalog.offers[key] = offer
	}
	return catalog, nil
}

func parseInstallationPlan(document []byte) (plan InstallationPlan, err error) {
	if len(document) == 0 || len(document) > maxPlanBytes || !utf8.Valid(document) {
		return plan, fmt.Errorf("%w: invalid plan size or encoding", supervision.ErrInvalid)
	}
	// Wrap both syntax failures and structural refusals in the public vocabulary.
	defer func() {
		if err != nil && !errors.Is(err, supervision.ErrConflict) {
			err = fmt.Errorf("%w: plan: %v", supervision.ErrInvalid, err)
		}
	}()
	fields, err := exactObject(document, "format", "domains")
	if err != nil {
		return plan, err
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(fields["domains"], &entries); err != nil {
		return plan, err
	}
	if len(entries) < 1 || len(entries) > maxDomains {
		return plan, fmt.Errorf("domain count must be in 1..%d", maxDomains)
	}
	for _, entry := range entries {
		if _, err := exactObject(entry, "instance", "run_id", "world", "resident_profile", "device_profile", "phase_limit"); err != nil {
			return plan, err
		}
	}
	if err := json.Unmarshal(document, &plan); err != nil {
		return plan, err
	}
	if plan.Format != InstallationPlanFormat {
		return plan, fmt.Errorf("unsupported format %q", plan.Format)
	}
	instances := make(map[string]bool, len(entries))
	runs := make(map[spec.RunID]bool, len(entries))
	for _, domain := range plan.Domains {
		if !validInstance(domain.Instance) || !validName(string(domain.RunID), 256, "-_.:") {
			return plan, fmt.Errorf("invalid instance %q or run ID %q", domain.Instance, domain.RunID)
		}
		folded := strings.ToLower(domain.Instance)
		if instances[folded] || runs[domain.RunID] {
			return plan, fmt.Errorf("%w: repeated instance %q or run ID %q", supervision.ErrConflict, domain.Instance, domain.RunID)
		}
		instances[folded], runs[domain.RunID] = true, true
	}
	return plan, nil
}

// encoding/json alone accepts duplicate fields and case-folded aliases.
func exactObject(raw []byte, names ...string) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return nil, errors.New("expected an object")
	}
	fields := make(map[string]json.RawMessage, len(names))
	for _, name := range names {
		fields[name] = nil
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		name, _ := token.(string)
		old, allowed := fields[name]
		if !allowed || old != nil {
			return nil, fmt.Errorf("unknown or duplicate field %q", name)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		if bytes.Equal(value, []byte("null")) {
			return nil, fmt.Errorf("null field %q", name)
		}
		fields[name] = value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("trailing content after object")
	}
	for _, name := range names {
		if fields[name] == nil {
			return nil, fmt.Errorf("missing field %q", name)
		}
	}
	return fields, nil
}

func asciiAlphanumeric(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func validName(name string, limit int, punctuation string) bool {
	if len(name) < 1 || len(name) > limit {
		return false
	}
	for index := 0; index < len(name); index++ {
		if !asciiAlphanumeric(name[index]) && strings.IndexByte(punctuation, name[index]) < 0 {
			return false
		}
	}
	return true
}

func validInstance(name string) bool {
	if !validName(name, 64, "-_") || !asciiAlphanumeric(name[0]) {
		return false
	}
	upper := strings.ToUpper(name)
	switch upper {
	case "OWNER", "CON", "PRN", "AUX", "NUL":
		return false
	}
	return !(len(upper) == 4 && (upper[:3] == "COM" || upper[:3] == "LPT") && upper[3] >= '1' && upper[3] <= '9')
}

// PlannedDomainIdentity is the structural identity pinned for a single domain.
type PlannedDomainIdentity struct {
	Instance        string                       `json:"instance"`
	World           string                       `json:"world"`
	ResidentProfile string                       `json:"resident_profile"`
	DeviceProfile   string                       `json:"device_profile"`
	OfferVersion    string                       `json:"offer_version"`
	PhaseLimit      int                          `json:"phase_limit"`
	Operator        supervision.OperatorIdentity `json:"operator"`
	HostBindings    []genesis.HostBinding        `json:"host_bindings"`
}

// PlannedExplanation describes validated intent, not installed state.
type PlannedExplanation struct {
	PlanDigest     spec.Hash               `json:"plan_digest"`
	ManifestDigest spec.Hash               `json:"manifest_digest"`
	Domains        []PlannedDomainIdentity `json:"domains"`
}

type resolvedDomain struct {
	plan      PlannedDomain
	offer     InstallationOffer
	binding   *supervision.OperatorBinding
	residents []spec.SelfID
}

type resolvedPlan struct {
	report   PlannedExplanation
	manifest []byte
	domains  []resolvedDomain
}

// ExplainPlanned preflights every domain without opening stores, taking
// custody, constructing devices or running phases.
func (catalog InstallationCatalog) ExplainPlanned(document []byte) (PlannedExplanation, error) {
	resolved, err := catalog.resolve(document)
	return resolved.report, err
}

func (catalog InstallationCatalog) resolve(document []byte) (resolvedPlan, error) {
	plan, err := parseInstallationPlan(document)
	if err != nil {
		return resolvedPlan{}, err
	}
	domains := make([]resolvedDomain, len(plan.Domains))
	for index, domain := range plan.Domains {
		offer, ok := catalog.offers[domain.key()]
		if !ok || domain.PhaseLimit < offer.MinimumPhases || domain.PhaseLimit > offer.MaximumPhases {
			return resolvedPlan{}, fmt.Errorf("%w: domain %q has no matching offer for tuple %q/%q/%q at phase limit %d",
				supervision.ErrInvalid, domain.Instance, domain.World, domain.ResidentProfile, domain.DeviceProfile, domain.PhaseLimit)
		}
		domains[index] = resolvedDomain{plan: domain, offer: offer}
	}
	identities := make([]PlannedDomainIdentity, 0, len(domains))
	for index := range domains {
		domain := &domains[index]
		identity, err := domain.bind()
		if err != nil {
			return resolvedPlan{}, fmt.Errorf("domain %q: %w", domain.plan.Instance, err)
		}
		identities = append(identities, identity)
	}
	planDigest, err := spec.CanonicalDigest(plan)
	if err != nil {
		return resolvedPlan{}, err
	}
	manifestDigest, manifest, err := sealManifest(planDigest, identities)
	if err != nil {
		return resolvedPlan{}, err
	}
	return resolvedPlan{report: PlannedExplanation{planDigest, manifestDigest, identities}, manifest: manifest, domains: domains}, nil
}

func (domain *resolvedDomain) bind() (PlannedDomainIdentity, error) {
	hosted, config, err := domain.offer.Assemble()
	if err != nil {
		return PlannedDomainIdentity{}, err
	}
	if hosted == nil || hosted.Realm() == nil {
		return PlannedDomainIdentity{}, fmt.Errorf("%w: missing hosted realm", supervision.ErrInvalid)
	}
	config.RunID, config.PhaseLimit = domain.plan.RunID, domain.plan.PhaseLimit
	// Match the owned typed form used by BindOperator, including JSON fields
	// supplied as raw values, without retaining caller-owned configurations.
	raw, err := json.Marshal(config)
	if err != nil {
		return PlannedDomainIdentity{}, err
	}
	var owned supervision.Config
	if err := json.Unmarshal(raw, &owned); err != nil {
		return PlannedDomainIdentity{}, err
	}
	configDigest, err := spec.CanonicalDigest(owned)
	if err != nil {
		return PlannedDomainIdentity{}, err
	}
	identity := supervision.OperatorIdentity{
		RunID: owned.RunID, GenesisSelf: owned.GenesisSelf,
		Scripture: hosted.Realm().ContentHash(), ConfigDigest: configDigest,
	}
	domain.binding, err = supervision.BindOperator(hosted, owned, identity)
	if err != nil {
		return PlannedDomainIdentity{}, err
	}
	for _, member := range owned.Residents {
		domain.residents = append(domain.residents, member.SelfID)
	}
	return PlannedDomainIdentity{
		Instance: domain.plan.Instance, World: domain.plan.World, ResidentProfile: domain.plan.ResidentProfile,
		DeviceProfile: domain.plan.DeviceProfile, OfferVersion: domain.offer.Version,
		PhaseLimit: domain.plan.PhaseLimit, Operator: identity, HostBindings: hosted.Realm().Registry().Bindings(),
	}, nil
}
