package realm

// This file resolves one captured closure into one admitted world.
//
// Resolution is construction, not repair. The original sealed base is admitted
// exactly as it arrived, every overlay's additions are applied as typed
// declarations, and the two derived identities this cut names - the genesis
// factual-state seal over the complete seeded facts, and the Realm content
// seal with its own hash blanked - are recomputed by the rite the covenant
// already owns. Nothing else is recomputed: every existing declaration keeps
// its bytes, its sequence and its meaning.
//
// The resolution receipt is separate provenance. It records which packages
// were resolved, in which order, under which target, and what each step
// sealed. It is never a Realm field, an event, a checkpoint or a name: a world
// does not become a different world because a receipt was lost, and a receipt
// does not become authority because a digest matched.

import (
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// ResolutionFormat names the canonical receipt written by Resolve.
const ResolutionFormat = "origin-realm-resolution/1"

// Expectations are the identities the caller pinned before any candidate was
// read: the package identity the closure must resolve to, and the seal the
// resolved world must bear.
type Expectations struct {
	// RootPackage is the expected identity of the closure's leaf package.
	RootPackage spec.Hash
	// Realm is the expected content seal of the resolved world.
	Realm spec.Hash
}

// ResolvedPackage is one admitted world together with the identities and the
// receipt that prove how it was built. Every accessor hands out an owned copy;
// no accessor exposes a retained buffer, map or handle.
type ResolvedPackage struct {
	rootPackage spec.Hash
	realmSeal   spec.Hash
	scripture   []byte
	baseRaw     []byte
	baseRawSHA  spec.Hash
	receipt     []byte
	receiptSeal spec.Hash
	hosted      *kernel.HostedRealm
}

// RootPackage names the leaf package identity this resolution admitted.
func (resolved *ResolvedPackage) RootPackage() spec.Hash { return resolved.rootPackage }

// RealmSeal names the content seal of the resolved world.
func (resolved *ResolvedPackage) RealmSeal() spec.Hash { return resolved.realmSeal }

// Scripture returns an owned copy of the exact resolved scripture this
// resolution admitted. For a base-only closure these are the original raw
// Realm bytes, unchanged.
func (resolved *ResolvedPackage) Scripture() []byte {
	return append([]byte(nil), resolved.scripture...)
}

// BaseScripture returns an owned copy of the original raw Realm transport the
// base package declared. It is kept apart from Scripture on purpose: the
// ResolvedPackage's own canonical seal is over resolved content, while these
// bytes are what arrived, and a caller that means to prove the base was not
// rewritten must read them here.
func (resolved *ResolvedPackage) BaseScripture() []byte {
	return append([]byte(nil), resolved.baseRaw...)
}

// CanonicalReceipt returns an owned copy of the canonical resolution receipt.
func (resolved *ResolvedPackage) CanonicalReceipt() []byte {
	return append([]byte(nil), resolved.receipt...)
}

// ReceiptSeal names the SHA-256 of the canonical resolution receipt.
func (resolved *ResolvedPackage) ReceiptSeal() spec.Hash { return resolved.receiptSeal }

// HostedRealm returns a detached view of the admitted world, for the existing
// replay, checkpoint and history doors. Assigning to the returned handle
// replaces the caller's variable and nothing else: the state this
// ResolvedPackage retained is not reachable through it for mutation.
func (resolved *ResolvedPackage) HostedRealm() *kernel.HostedRealm {
	if resolved == nil || resolved.hosted == nil {
		return nil
	}
	view := *resolved.hosted
	return &view
}

// Resolve validates the whole closure before publishing anything: every
// target matches the base Realm's own identity, every base edge and the
// caller's final seal are compared, every duplicate is refused, and every
// intermediate as well as the final world is admitted through the Host's own
// gates. A failure yields no handle, no receipt and no carrier.
func Resolve(captured *CapturedPackages, want Expectations, host *kernel.Host) (*ResolvedPackage, error) {
	if captured == nil || captured.base == nil || captured.leaf == nil {
		return nil, fmt.Errorf("%w: no captured closure was supplied", ErrInput)
	}
	if host == nil {
		return nil, fmt.Errorf("%w: resolution needs a Host installation", ErrInput)
	}
	root, err := sanitizeHash("expected root package", string(want.RootPackage))
	if err != nil {
		return nil, err
	}
	final, err := sanitizeHash("expected final realm", string(want.Realm))
	if err != nil {
		return nil, err
	}
	if captured.leaf.id != root {
		return nil, fmt.Errorf("%w: the closure's leaf package is %s where the caller pinned %s",
			ErrIdentity, captured.leaf.id, root)
	}

	// The base is admitted as it arrived. A Host that refuses it - a seal that
	// does not match its own content, an unavailable version, book, surface or
	// value reader - refuses the whole resolution here, before any addition
	// has been applied to anything.
	baseHosted, err := host.Summon(captured.baseRaw)
	if err != nil {
		return nil, fmt.Errorf("%w: the base Realm was refused by the Host: %w", ErrTarget, err)
	}
	baseView := baseHosted.Realm()
	if baseView == nil {
		return nil, fmt.Errorf("%w: the Host admitted the base Realm without a readable world", ErrInput)
	}
	baseSeal := baseView.ContentHash()
	if baseSeal != captured.base.realmContentHash {
		return nil, fmt.Errorf("%w: the base package declares realm_content_hash %s while the admitted Realm seals to %s",
			ErrIdentity, captured.base.realmContentHash, baseSeal)
	}
	identity := baseView.Realm().Identity
	identityTree, err := identityTargetTree(identity)
	if err != nil {
		return nil, err
	}
	matches := make([]*packageStatement, 0, len(captured.overlays)+1)
	matches = append(matches, captured.base)
	matches = append(matches, captured.overlays...)
	for _, statement := range matches {
		if err := matchTarget(statement, identityTree); err != nil {
			return nil, err
		}
	}

	owners := make(map[string]string, 1024)
	recordRealmOwners(owners, captured.base.id, baseView.Realm())

	previousID := captured.base.id
	previousSeal := baseSeal
	scripture := append([]byte(nil), captured.baseRaw...)
	hosted := baseHosted
	working := baseView.Realm()
	rows := []chainRow{{
		packageID:     captured.base.id,
		statementSHA:  captured.base.rawSHA256,
		resultingSeal: baseSeal,
	}}

	for _, overlay := range captured.overlays {
		if overlay.basePackageID != previousID {
			return nil, fmt.Errorf("%w: package %s declares base package %s where the chain stands at %s",
				ErrIdentity, overlay.id, overlay.basePackageID, previousID)
		}
		if overlay.baseRealmHash != previousSeal {
			return nil, fmt.Errorf("%w: package %s declares base realm seal %s where the chain's Realm seals to %s",
				ErrIdentity, overlay.id, overlay.baseRealmHash, previousSeal)
		}
		if err := detectConflicts(overlay, owners); err != nil {
			return nil, err
		}
		next := applyAdditions(working, overlay.additions)
		seal, err := reseal(&next)
		if err != nil {
			return nil, err
		}
		emitted, err := json.Marshal(next)
		if err != nil {
			return nil, fmt.Errorf("%w: package %s produced a Realm this build cannot write: %v",
				ErrInput, overlay.id, err)
		}
		if len(emitted) > limitRealmBytes {
			return nil, fmt.Errorf("%w: package %s produced a %d-byte Realm, over the %d-byte ceiling",
				ErrLimit, overlay.id, len(emitted), limitRealmBytes)
		}
		// The same gates that admitted the base judge this intermediate: a
		// missing required component, an unknown archetype or location, a
		// value outside its declared kind, an unavailable book - all of them
		// refuse here, and no later package exists that could repair it.
		admitted, err := host.Summon(emitted)
		if err != nil {
			return nil, fmt.Errorf("%w: package %s produced a Realm the Host refused: %w", ErrTarget, overlay.id, err)
		}
		admittedView := admitted.Realm()
		if admittedView == nil {
			return nil, fmt.Errorf("%w: package %s was admitted without a readable world", ErrInput, overlay.id)
		}
		if admittedView.ContentHash() != seal {
			return nil, fmt.Errorf("%w: package %s admitted under seal %s while this resolution computed %s",
				ErrIdentity, overlay.id, admittedView.ContentHash(), seal)
		}
		recordRealmOwners(owners, overlay.id, admittedView.Realm())

		working = admittedView.Realm()
		hosted = admitted
		scripture = emitted
		previousID = overlay.id
		previousSeal = seal
		rows = append(rows, chainRow{
			packageID:     overlay.id,
			basePackageID: overlay.basePackageID,
			baseRealmHash: overlay.baseRealmHash,
			statementSHA:  overlay.rawSHA256,
			resultingSeal: seal,
		})
	}

	if previousSeal != final {
		return nil, fmt.Errorf("%w: the resolved Realm seals to %s where the caller pinned %s",
			ErrIdentity, previousSeal, final)
	}
	receipt, err := buildReceipt(captured.base.target.tree, root, final, captured.baseRawSHA, rows)
	if err != nil {
		return nil, err
	}
	return &ResolvedPackage{
		rootPackage: root,
		realmSeal:   final,
		scripture:   append([]byte(nil), scripture...),
		baseRaw:     append([]byte(nil), captured.baseRaw...),
		baseRawSHA:  captured.baseRawSHA,
		receipt:     receipt,
		receiptSeal: spec.DigestOf(receipt),
		hosted:      hosted,
	}, nil
}

// targetTree is the canonical tree of the target writing as captured.
type chainRow struct {
	packageID     spec.Hash
	basePackageID spec.Hash
	baseRealmHash spec.Hash
	statementSHA  spec.Hash
	resultingSeal spec.Hash
}

// identityTargetTree renders the base Realm's own identity writing as a
// canonical target tree: the exact protocol version, the rulebook only when
// the identity writes one, and the rulebook binding only when the identity
// carries one.
func identityTargetTree(identity spec.IdentityDeclaration) (map[string]any, error) {
	tree := map[string]any{"protocol_version": identity.ProtocolVersion}
	if identity.Rulebook != "" {
		tree["rulebook"] = identity.Rulebook
	}
	binding := identity.RulebookBinding
	if binding == nil {
		return tree, nil
	}
	if binding.Surface == nil {
		return nil, fmt.Errorf(
			"%w: the base identity's rulebook binding writes a null surface, and this grammar reproduces omission rather than null; no target spelling matches it",
			ErrTarget)
	}
	surface := make([]any, 0, len(binding.Surface))
	for _, entry := range binding.Surface {
		surface = append(surface, entry)
	}
	bindingTree := map[string]any{"version": binding.Version, "surface": surface}
	if binding.Values != nil {
		valuesTree, err := descriptorTree(binding.Values)
		if err != nil {
			return nil, err
		}
		bindingTree["values"] = valuesTree
	}
	tree["rulebook_binding"] = bindingTree
	return tree, nil
}

func descriptorTree(descriptor *spec.ValuesDescriptor) (map[string]any, error) {
	readers := make([]any, 0, len(descriptor.Readers))
	for _, contract := range descriptor.Readers {
		readers = append(readers, map[string]any{
			"kind":            string(contract.Kind),
			"implementation":  contract.Implementation,
			"version":         contract.Version,
			"contract_digest": string(contract.ContractDigest),
		})
	}
	return map[string]any{"abi": descriptor.ABI, "readers": readers}, nil
}

// matchTarget proves one package declares exactly the base Realm's own
// interpretation, rendered the one way this grammar can render it.
func matchTarget(statement *packageStatement, identityTree map[string]any) error {
	want, err := canonicalJSON(identityTree)
	if err != nil {
		return err
	}
	got, err := canonicalJSON(statement.target.tree)
	if err != nil {
		return err
	}
	if !bytesEqual(want, got) {
		return fmt.Errorf(
			"%w: package %s declares target %s where the base Realm's own identity reads %s",
			ErrTarget, statement.id, got, want)
	}
	return nil
}

// recordRealmOwners registers the names this admitted world holds under the
// package that introduced them, so a later duplicate can name the owner.
//
// Only names not already registered are recorded. An overlay that merely
// carries a name it did not introduce - because it builds on a realm that
// already had it - does not become its owner: the first introducer keeps the
// name, which is what a refusal has to say when it names both sides.
func recordRealmOwners(owners map[string]string, owner spec.Hash, realm spec.Realm) {
	label := "package " + string(owner)
	for _, component := range realm.Ontology.Components {
		recordIntroduced(owners, additionKey(AdditionComponent, string(component.ComponentID)), label)
	}
	for _, archetype := range realm.Ontology.Archetypes {
		recordIntroduced(owners, additionKey(AdditionArchetype, string(archetype.ArchetypeID)), label)
	}
	for _, entity := range realm.Genesis.InitialEntities {
		recordIntroduced(owners, additionKey(AdditionInitialEntity, string(entity.EntityID)), label)
	}
}

// recordIntroduced keeps the first introducing owner of one name.
func recordIntroduced(owners map[string]string, key, label string) {
	if _, held := owners[key]; held {
		return
	}
	owners[key] = label
}

func additionKey(kind AdditionKind, id string) string {
	return string(kind) + "\x00" + id
}

// detectConflicts refuses a duplicate (kind,id) - within the batch, against
// the base Realm, or against any earlier overlay - even when the two
// declarations are byte-identical. Both owners are named.
func detectConflicts(statement *packageStatement, owners map[string]string) error {
	batch := make(map[string]struct{}, len(statement.additions))
	for _, entry := range statement.additions {
		key := additionKey(entry.kind, entry.id)
		if _, twice := batch[key]; twice {
			return fmt.Errorf("%w: (%s,%s) is declared twice by package %s",
				ErrConflict, entry.kind, entry.id, statement.id)
		}
		batch[key] = struct{}{}
		if holder, held := owners[key]; held {
			return fmt.Errorf("%w: (%s,%s) is declared by package %s and already owned by %s",
				ErrConflict, entry.kind, entry.id, statement.id, holder)
		}
	}
	return nil
}

// applyAdditions appends this batch's typed declarations to their selected
// collections, in the batch's (kind,id) order, after every existing sequence.
func applyAdditions(realm spec.Realm, additions []addition) spec.Realm {
	var components, archetypes, entities int
	for _, entry := range additions {
		switch entry.kind {
		case AdditionComponent:
			components++
		case AdditionArchetype:
			archetypes++
		case AdditionInitialEntity:
			entities++
		}
	}
	// Own each affected backing array once, including room for the whole batch.
	// Unaffected collections and the declarations' nested values stay unchanged.
	if components > 0 {
		previous := realm.Ontology.Components
		realm.Ontology.Components = make([]spec.ComponentDeclaration, len(previous), len(previous)+components)
		copy(realm.Ontology.Components, previous)
	}
	if archetypes > 0 {
		previous := realm.Ontology.Archetypes
		realm.Ontology.Archetypes = make([]spec.ArchetypeDeclaration, len(previous), len(previous)+archetypes)
		copy(realm.Ontology.Archetypes, previous)
	}
	if entities > 0 {
		previous := realm.Genesis.InitialEntities
		realm.Genesis.InitialEntities = make([]spec.InitialEntity, len(previous), len(previous)+entities)
		copy(realm.Genesis.InitialEntities, previous)
	}
	for _, entry := range additions {
		switch entry.kind {
		case AdditionComponent:
			realm.Ontology.Components = append(realm.Ontology.Components, *entry.component)
		case AdditionArchetype:
			realm.Ontology.Archetypes = append(realm.Ontology.Archetypes, *entry.archetype)
		case AdditionInitialEntity:
			realm.Genesis.InitialEntities = append(realm.Genesis.InitialEntities, *entry.entity)
		}
	}
	return realm
}

// reseal recomputes the two derived identities this cut names: the genesis
// factual-state seal over the complete seeded facts at the unchanged
// checkpoint reference and moment, and the Realm content seal over the
// canonical scripture with its own hash blanked.
func reseal(realm *spec.Realm) (spec.Hash, error) {
	writer := string(realm.Genesis.Checkpoint.Ref)
	facts := make(map[string]any)
	for _, entity := range realm.Genesis.InitialEntities {
		for component, raw := range entity.Components {
			value, err := spec.CanonicalValue(raw)
			if err != nil {
				return "", fmt.Errorf("%w: genesis fact %s.%s cannot be owned: %v",
					ErrInput, entity.EntityID, component, err)
			}
			facts["entities."+string(entity.EntityID)+"."+string(component)] = map[string]any{
				"value":  value,
				"writer": writer,
				"moment": uint64(realm.Genesis.Checkpoint.At),
			}
		}
	}
	stateHash, err := spec.CanonicalDigest(facts)
	if err != nil {
		return "", fmt.Errorf("%w: genesis factual state cannot be sealed: %v", ErrInput, err)
	}
	realm.Genesis.Checkpoint.StateHash = stateHash
	seal, err := spec.ComputeContentHash(*realm)
	if err != nil {
		return "", fmt.Errorf("%w: resolved content cannot be sealed: %v", ErrInput, err)
	}
	realm.Identity.ContentHash = seal
	return seal, nil
}

// buildReceipt renders the canonical resolution receipt: the target
// interpretation, the root package and final seal, the base transport digest,
// and the complete base-to-root derivation.
func buildReceipt(
	target map[string]any,
	root spec.Hash,
	final spec.Hash,
	baseRawSHA spec.Hash,
	rows []chainRow,
) ([]byte, error) {
	if target == nil {
		return nil, fmt.Errorf("%w: resolution receipt needs the captured target", ErrInput)
	}
	derivation := make([]any, 0, len(rows))
	for _, row := range rows {
		entry := map[string]any{
			"package_id":                   string(row.packageID),
			"statement_sha256":             string(row.statementSHA),
			"resulting_realm_content_hash": string(row.resultingSeal),
		}
		if row.basePackageID != "" {
			entry["base_package_id"] = string(row.basePackageID)
			entry["base_realm_content_hash"] = string(row.baseRealmHash)
		}
		derivation = append(derivation, entry)
	}
	receipt := map[string]any{
		"format":             ResolutionFormat,
		"target":             target,
		"root_package":       string(root),
		"realm_content_hash": string(final),
		"base_realm_sha256":  string(baseRawSHA),
		"derivation":         derivation,
	}
	canonical, err := canonicalJSON(receipt)
	if err != nil {
		return nil, err
	}
	return canonical, nil
}

// ResolutionReceiptTarget is one row of a parsed resolution receipt, read back
// for callers that inspect provenance without trusting prose.
type ResolutionReceiptRow struct {
	PackageID     spec.Hash
	BasePackageID spec.Hash
	BaseRealmHash spec.Hash
	StatementSHA  spec.Hash
	ResultingSeal spec.Hash
}

// ParseResolutionReceipt reads a canonical receipt back through this package's
// own bounded, closed reader. It exists so a caller can compare a receipt it
// was handed against one it resolved itself, without a second spelling of the
// format growing anywhere else.
func ParseResolutionReceipt(raw []byte) (target map[string]any, rows []ResolutionReceiptRow, err error) {
	tree, err := decodeBoundedJSON(raw, limitStatementBytes, "resolution receipt")
	if err != nil {
		return nil, nil, err
	}
	object, err := requireObject(tree, "resolution receipt")
	if err != nil {
		return nil, nil, err
	}
	if err := requireExactKeys(object, "resolution receipt",
		"format", "target", "root_package", "realm_content_hash", "base_realm_sha256", "derivation"); err != nil {
		return nil, nil, err
	}
	format, err := requireString(object, "resolution receipt", "format")
	if err != nil {
		return nil, nil, err
	}
	if format != ResolutionFormat {
		return nil, nil, fmt.Errorf("%w: receipt format %q is not %q", ErrInput, format, ResolutionFormat)
	}
	target, err = requireObject(object["target"], "resolution receipt target")
	if err != nil {
		return nil, nil, err
	}
	entries, err := requireArray(object, "resolution receipt", "derivation")
	if err != nil {
		return nil, nil, err
	}
	rows = make([]ResolutionReceiptRow, 0, len(entries))
	for index, value := range entries {
		what := fmt.Sprintf("resolution receipt derivation[%d]", index)
		entry, err := requireObject(value, what)
		if err != nil {
			return nil, nil, err
		}
		row := ResolutionReceiptRow{}
		packageID, err := requireString(entry, what, "package_id")
		if err != nil {
			return nil, nil, err
		}
		if row.PackageID, err = sanitizeHash(what+" package_id", packageID); err != nil {
			return nil, nil, err
		}
		statementSHA, err := requireString(entry, what, "statement_sha256")
		if err != nil {
			return nil, nil, err
		}
		if row.StatementSHA, err = sanitizeHash(what+" statement_sha256", statementSHA); err != nil {
			return nil, nil, err
		}
		resulting, err := requireString(entry, what, "resulting_realm_content_hash")
		if err != nil {
			return nil, nil, err
		}
		if row.ResultingSeal, err = sanitizeHash(what+" resulting_realm_content_hash", resulting); err != nil {
			return nil, nil, err
		}
		if baseID, declared := entry["base_package_id"]; declared {
			text, ok := baseID.(string)
			if !ok {
				return nil, nil, fmt.Errorf("%w: %s base_package_id is not a string", ErrInput, what)
			}
			if row.BasePackageID, err = sanitizeHash(what+" base_package_id", text); err != nil {
				return nil, nil, err
			}
		}
		if baseRealm, declared := entry["base_realm_content_hash"]; declared {
			text, ok := baseRealm.(string)
			if !ok {
				return nil, nil, fmt.Errorf("%w: %s base_realm_content_hash is not a string", ErrInput, what)
			}
			if row.BaseRealmHash, err = sanitizeHash(what+" base_realm_content_hash", text); err != nil {
				return nil, nil, err
			}
		}
		rows = append(rows, row)
	}
	return target, rows, nil
}

func bytesEqual(left, right []byte) bool {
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
