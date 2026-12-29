package spec

import (
	"errors"
	"fmt"
)

// RealmProtocolIdentifier names this covenant on protocol boundaries. The
// version remains separate because operation-layer declarations carry only the
// exact protocol version.
const RealmProtocolIdentifier = "origin-realm/" + ProtocolVersion

const retiredRoomProtocolIdentifier = "origin-room/0.1.0"

// LegacyManifestV1 is the narrow manifest-era shape accepted for migration only.
type LegacyManifestV1 struct {
	Schema          string `json:"$schema"`
	ID              string `json:"id"`
	Name            string `json:"name"`
	Version         string `json:"version"`
	ProtocolVersion string `json:"protocol_version"`
	Description     string `json:"description"`
	Materialization struct {
		Strategy string `json:"strategy"`
	} `json:"materialization"`
}

// MigrationIssue makes every nonmechanical conversion visible to the author.
type MigrationIssue struct {
	Class    string `json:"class"`
	Field    string `json:"field"`
	Severity string `json:"severity"`
	Reason   string `json:"reason"`
}

// MigrationReport never pretends that a partial legacy package is an aion.
type MigrationReport struct {
	SourceSchema string           `json:"source_schema"`
	TargetSchema string           `json:"target_schema"`
	Mapped       []string         `json:"mapped"`
	Issues       []MigrationIssue `json:"issues"`
	Complete     bool             `json:"complete"`
}

// MigrateLegacyIdentity maps only facts whose target semantics are exact.
func MigrateLegacyIdentity(legacy LegacyManifestV1, contentHash Hash) (IdentityDeclaration, MigrationReport, error) {
	// The former Realm wire name is not a legacy world-package schema and has no
	// compatibility interpretation. Refuse it explicitly so a caller cannot
	// mistake a name-only protocol break for a migration path.
	if legacy.Schema == retiredRoomProtocolIdentifier {
		return IdentityDeclaration{}, MigrationReport{}, fmt.Errorf(
			"protocol identifier %q is unsupported; use %q",
			legacy.Schema, RealmProtocolIdentifier)
	}
	if legacy.ID == "" || legacy.Name == "" || legacy.Version == "" {
		return IdentityDeclaration{}, MigrationReport{}, errors.New("legacy manifest lacks id, name, or version")
	}
	identity := IdentityDeclaration{
		DeclarationMark: DeclarationMark{Semantic: true},
		AionID:          RealmID(legacy.ID),
		Name:            legacy.Name,
		Version:         legacy.Version,
		ProtocolVersion: ProtocolVersion,
		HashAlgorithm:   "sha256-v1",
		ContentHash:     contentHash,
	}
	report := MigrationReport{
		SourceSchema: legacy.Schema,
		TargetSchema: RealmProtocolIdentifier,
		Mapped: []string{
			"manifest.id -> identity.aion_id",
			"manifest.name -> identity.name",
			"manifest.version -> identity.version",
		},
		Issues: []MigrationIssue{
			{Class: "identity", Field: "protocol_version", Severity: "review", Reason: fmt.Sprintf("legacy range %q cannot pin an interpreter; target is explicitly 0.1.0", legacy.ProtocolVersion)},
			{Class: "identity", Field: "content_hash", Severity: "review", Reason: "legacy manifests contain no resolved semantic content hash; caller supplied the commitment"},
			{Class: "genesis", Field: "*", Severity: "missing", Reason: "genesis is outside the legacy manifest entry-point contract"},
			{Class: "ontology", Field: "*", Severity: "manual", Reason: "component files require typed-schema conversion"},
			{Class: "space", Field: "*", Severity: "manual", Reason: "terrain prose does not define closed topology"},
			{Class: "verbs", Field: "*", Severity: "manual", Reason: "embodiment actions lack exact argument and law bindings"},
			{Class: "laws", Field: "*", Severity: "manual", Reason: "declared laws are not implementation-bound"},
			{Class: "time", Field: "*", Severity: "manual", Reason: "legacy epochs conflate strata, regimes, and law epochs"},
			{Class: "dynamics", Field: "*", Severity: "manual", Reason: "drivers and events are not executable grammar"},
			{Class: "observation", Field: "*", Severity: "manual", Reason: "embodiment data is not a perception projection"},
			{Class: "lifecycle", Field: "*", Severity: "missing", Reason: "no terminal automaton exists"},
			{Class: "boundary", Field: "*", Severity: "missing", Reason: "no admission or export policy exists"},
			{Class: "materialization", Field: "strategy", Severity: "manual", Reason: fmt.Sprintf("legacy strategy %q has no tier or refinement semantics", legacy.Materialization.Strategy)},
		},
		Complete: false,
	}
	if err := identity.Sanctify(); err != nil {
		return IdentityDeclaration{}, report, err
	}
	return identity, report, nil
}
