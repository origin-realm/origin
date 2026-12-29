package realm

// This file owns the closed grammar of origin-realm-additions/1 and the
// capture that precedes any resolution.
//
// A capture is deliberately boring. It takes the exact buffers the caller
// supplied, checks each one against the pin the caller supplied separately,
// keeps private copies, and parses those same copies. Nothing is read from a
// filesystem, a network, an environment variable or a registry: a package
// identity that could be invented by the reader would not be an identity.
//
// Two statement shapes exist and only two. A base statement names the target
// interpretation and the resolved Realm seal it declares; an overlay statement
// additionally names the package identity and resolved seal it was built
// against, and carries additions. Neither shape carries its own package
// identity, its own resulting seal, a path, a timestamp, or anything else that
// would make the identity depend on how it was transported.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/origin-realm/origin/proto/spec"
)

// Format is the one dialect this package speaks. A statement written in any
// other dialect, or against a later edition of this one, refuses: a wrapper
// that guessed at a near-miss format would seal meaning nobody declared.
const Format = "origin-realm-additions/1"

// The stable refusal categories. Callers branch on these with errors.Is; the
// text around them names the exact member, pin, package or owner at fault.
var (
	// ErrInput refuses a shape the grammar does not read.
	ErrInput = errors.New("realm: input refused")
	// ErrLimit refuses input beyond the finite bounds in canonical.go.
	ErrLimit = errors.New("realm: input over limit")
	// ErrIdentity refuses a raw, package, base or final identity that does
	// not match what the caller pinned.
	ErrIdentity = errors.New("realm: identity mismatch")
	// ErrConflict refuses a duplicate (kind,id) addition, equal bytes included.
	ErrConflict = errors.New("realm: duplicate addition")
	// ErrTarget refuses a target interpretation that does not match the base
	// Realm's own identity, or one the Host cannot honour.
	ErrTarget = errors.New("realm: target mismatch")
	// ErrExistingCarrier refuses a fresh-run carrier that already exists.
	ErrExistingCarrier = errors.New("realm: carrier exists")
)

// StatementKind names the two closed statement shapes.
type StatementKind string

const (
	// KindBase declares an already-resolved Realm and its seal.
	KindBase StatementKind = "base"
	// KindOverlay declares additions on top of one exact base package.
	KindOverlay StatementKind = "overlay"
)

// AdditionKind names the three typed addition kinds of this first edition.
// A law, verb, driver, resident, boundary, time or materialization
// contribution is not among them and is refused as an unknown operation.
type AdditionKind string

const (
	AdditionComponent     AdditionKind = "component"
	AdditionArchetype     AdditionKind = "archetype"
	AdditionInitialEntity AdditionKind = "initial-entity"
)

// PinnedBytes is one raw input buffer together with the SHA-256 the caller
// supplies separately for it. The two travel apart on purpose: an identity
// that could be read out of the same buffer it judges would check nothing.
type PinnedBytes struct {
	// Bytes is the raw buffer as it arrived.
	Bytes []byte
	// SHA256 is the caller's independent commitment to those exact bytes.
	SHA256 spec.Hash
}

// PackageInput is one raw package statement together with the package identity
// the caller expects it to have.
type PackageInput struct {
	// Statement is the raw statement, authored or canonical, exactly as it arrived.
	Statement []byte
	// ExpectedID is the independently supplied expected package identity.
	ExpectedID spec.Hash
}

// CaptureInput is one complete closure to capture: the packages and the one
// raw Realm the base statement speaks for.
type CaptureInput struct {
	// Packages is the closure in any order; order is not precedence.
	Packages []PackageInput
	// BaseRealm is the raw resolved Realm the base package declares.
	BaseRealm PinnedBytes
}

// addition is one captured typed addition. Exactly one of the typed forms is
// set, according to kind. The declaration tree is the parsed object the
// canonical statement is rendered from, so the set's rendered order is the
// same order the typed additions are applied in.
type addition struct {
	kind            AdditionKind
	id              string
	declarationTree map[string]any
	component       *spec.ComponentDeclaration
	archetype       *spec.ArchetypeDeclaration
	entity          *spec.InitialEntity
}

// packageStatement is one captured statement. Every field is private: a caller
// receives identities and receipts, never a buffer it could edit in place.
type packageStatement struct {
	kind      StatementKind
	id        spec.Hash
	canonical []byte
	rawSHA256 spec.Hash
	target    targetWriting

	realmContentHash spec.Hash
	basePackageID    spec.Hash
	baseRealmHash    spec.Hash
	additions        []addition
}

// targetWriting is the captured target interpretation: the base Realm's exact
// protocol version together with its optional rulebook and rulebook binding,
// omission included. The parsed tree is kept so a receipt can render the very
// bytes the caller declared, not a second spelling assembled here.
type targetWriting struct {
	protocolVersion string
	rulebook        string
	binding         *spec.RulebookBinding
	tree            map[string]any
}

// CapturedPackages is one validated closure: the base package's raw Realm, the
// packages arranged into the single chain their declared base edges describe,
// and the leaf the caller's expectations must match.
type CapturedPackages struct {
	baseRaw    []byte
	baseRawSHA spec.Hash
	base       *packageStatement
	overlays   []*packageStatement
	leaf       *packageStatement
	additions  int
}

// RootPackage names the package identity of the closure's leaf.
func (captured *CapturedPackages) RootPackage() spec.Hash {
	if captured == nil || captured.leaf == nil {
		return ""
	}
	return captured.leaf.id
}

// Capture checks every pin and every limit, keeps private copies of the exact
// buffers, parses those same copies, and proves the closure is one finite
// base-to-leaf chain.
func Capture(input CaptureInput) (*CapturedPackages, error) {
	if len(input.Packages) == 0 {
		return nil, fmt.Errorf("%w: the closure names no package", ErrInput)
	}
	if len(input.Packages) > limitChainNodes {
		return nil, fmt.Errorf("%w: the closure names %d packages, over the %d-node ceiling",
			ErrLimit, len(input.Packages), limitChainNodes)
	}

	aggregate := len(input.BaseRealm.Bytes)
	if aggregate > limitClosureBytes {
		return nil, fmt.Errorf("%w: the closure carries %d bytes, over the %d-byte ceiling",
			ErrLimit, aggregate, limitClosureBytes)
	}
	for index, entry := range input.Packages {
		aggregate += len(entry.Statement)
		if aggregate > limitClosureBytes {
			return nil, fmt.Errorf("%w: the closure carries more than %d bytes of input",
				ErrLimit, limitClosureBytes)
		}
		if len(entry.Statement) > limitStatementBytes {
			return nil, fmt.Errorf("%w: package %d is %d bytes, over the %d-byte statement ceiling",
				ErrLimit, index, len(entry.Statement), limitStatementBytes)
		}
	}

	baseRaw, baseRawSHA, err := verifyPin("base Realm", input.BaseRealm, limitRealmBytes)
	if err != nil {
		return nil, err
	}

	statements := make([]*packageStatement, 0, len(input.Packages))
	additions := 0
	for index, entry := range input.Packages {
		statement, err := captureStatement(entry, index)
		if err != nil {
			return nil, err
		}
		additions += len(statement.additions)
		if additions > limitAdditions {
			return nil, fmt.Errorf("%w: the closure carries more than %d additions", ErrLimit, limitAdditions)
		}
		statements = append(statements, statement)
	}

	base, overlays, leaf, err := arrangeChain(statements)
	if err != nil {
		return nil, err
	}
	return &CapturedPackages{
		baseRaw:    baseRaw,
		baseRawSHA: baseRawSHA,
		base:       base,
		overlays:   overlays,
		leaf:       leaf,
		additions:  additions,
	}, nil
}

// verifyPin owns the buffer, hashes that exact copy and compares the raw
// digest against the caller's independent pin.
func verifyPin(what string, pinned PinnedBytes, limit int) ([]byte, spec.Hash, error) {
	if len(pinned.Bytes) == 0 {
		return nil, "", fmt.Errorf("%w: %s is empty", ErrInput, what)
	}
	if len(pinned.Bytes) > limit {
		return nil, "", fmt.Errorf("%w: %s is %d bytes, over the %d-byte ceiling",
			ErrLimit, what, len(pinned.Bytes), limit)
	}
	pin, err := sanitizeHash(what+" pin", string(pinned.SHA256))
	if err != nil {
		return nil, "", err
	}
	owned := append([]byte(nil), pinned.Bytes...)
	measured := spec.DigestOf(owned)
	if measured != pin {
		return nil, "", fmt.Errorf("%w: %s pin %s does not match the supplied buffer (%s)",
			ErrIdentity, what, pin, measured)
	}
	return owned, pin, nil
}

// captureStatement pins, owns, parses and canonically renders one statement,
// then proves it carries the package identity the caller expected.
func captureStatement(input PackageInput, index int) (*packageStatement, error) {
	if len(input.Statement) == 0 {
		return nil, fmt.Errorf("%w: package %d is empty", ErrInput, index)
	}
	expected, err := sanitizeHash(fmt.Sprintf("package %d expected id", index), string(input.ExpectedID))
	if err != nil {
		return nil, err
	}
	owned := append([]byte(nil), input.Statement...)
	rawSHA := spec.DigestOf(owned)

	tree, err := decodeBoundedJSON(owned, limitStatementBytes, fmt.Sprintf("package %d", index))
	if err != nil {
		return nil, err
	}
	statement, err := interpretStatement(tree, rawSHA)
	if err != nil {
		return nil, err
	}
	if len(statement.canonical) > limitCanonicalStatementBytes {
		return nil, fmt.Errorf("%w: package %d renders to %d canonical bytes, over the %d-byte ceiling",
			ErrLimit, index, len(statement.canonical), limitCanonicalStatementBytes)
	}
	if statement.id != expected {
		return nil, fmt.Errorf("%w: package %d renders to %s where the caller pinned %s",
			ErrIdentity, index, statement.id, expected)
	}
	return statement, nil
}

// interpretStatement reads one validated tree into the closed statement shape
// and renders its canonical bytes. Additions are a set: they are ordered by
// (kind,id) before the statement is rendered, so a package authored in one
// order and the same package authored in another seal to one identity.
func interpretStatement(tree any, rawSHA spec.Hash) (*packageStatement, error) {
	object, err := requireObject(tree, "package statement")
	if err != nil {
		return nil, err
	}
	format, err := requireString(object, "package statement", "format")
	if err != nil {
		return nil, err
	}
	if format != Format {
		return nil, fmt.Errorf("%w: package format %q is not %q", ErrInput, format, Format)
	}
	kindText, err := requireString(object, "package statement", "kind")
	if err != nil {
		return nil, err
	}
	targetValue, err := requireMember(object, "package statement", "target")
	if err != nil {
		return nil, err
	}
	target, err := parseTarget(targetValue)
	if err != nil {
		return nil, err
	}

	statement := &packageStatement{
		rawSHA256: rawSHA,
		target:    target,
	}
	switch StatementKind(kindText) {
	case KindBase:
		if err := requireExactKeys(object, "base statement",
			"format", "kind", "target", "realm_content_hash"); err != nil {
			return nil, err
		}
		declared, err := requireString(object, "base statement", "realm_content_hash")
		if err != nil {
			return nil, err
		}
		hash, err := sanitizeHash("base realm_content_hash", declared)
		if err != nil {
			return nil, err
		}
		statement.kind = KindBase
		statement.realmContentHash = hash
	case KindOverlay:
		if err := requireExactKeys(object, "overlay statement",
			"format", "kind", "target", "base", "additions"); err != nil {
			return nil, err
		}
		baseValue, err := requireMember(object, "overlay statement", "base")
		if err != nil {
			return nil, err
		}
		baseObject, err := requireObject(baseValue, "overlay base")
		if err != nil {
			return nil, err
		}
		if err := requireExactKeys(baseObject, "overlay base", "package_id", "realm_content_hash"); err != nil {
			return nil, err
		}
		baseID, err := requireString(baseObject, "overlay base", "package_id")
		if err != nil {
			return nil, err
		}
		packageID, err := sanitizeHash("overlay base package_id", baseID)
		if err != nil {
			return nil, err
		}
		baseRealm, err := requireString(baseObject, "overlay base", "realm_content_hash")
		if err != nil {
			return nil, err
		}
		realmHash, err := sanitizeHash("overlay base realm_content_hash", baseRealm)
		if err != nil {
			return nil, err
		}
		entries, err := requireArray(object, "overlay statement", "additions")
		if err != nil {
			return nil, err
		}
		additions := make([]addition, 0, len(entries))
		for index, entry := range entries {
			parsed, err := parseAddition(entry, index, "statement "+string(rawSHA))
			if err != nil {
				return nil, err
			}
			additions = append(additions, parsed)
		}
		sort.SliceStable(additions, func(left, right int) bool {
			if additions[left].kind != additions[right].kind {
				return additions[left].kind < additions[right].kind
			}
			return additions[left].id < additions[right].id
		})
		ordered := make([]any, 0, len(additions))
		for _, entry := range additions {
			ordered = append(ordered, map[string]any{
				"kind":        string(entry.kind),
				"id":          entry.id,
				"declaration": entry.declarationTree,
			})
		}
		object["additions"] = ordered
		statement.kind = KindOverlay
		statement.basePackageID = packageID
		statement.baseRealmHash = realmHash
		statement.additions = additions
	default:
		return nil, fmt.Errorf("%w: package kind %q is not base or overlay", ErrInput, kindText)
	}
	canonical, err := canonicalJSON(object)
	if err != nil {
		return nil, err
	}
	statement.canonical = canonical
	statement.id = spec.DigestOf(canonical)
	return statement, nil
}

// parseTarget reads the target interpretation. It is the base Realm's own
// protocol version and its optional rulebook writing, verbatim: omission is
// preserved, and a null is refused by the reader before this point.
func parseTarget(value any) (targetWriting, error) {
	object, err := requireObject(value, "target")
	if err != nil {
		return targetWriting{}, err
	}
	if err := requireExactKeys(object, "target", "protocol_version", "rulebook", "rulebook_binding"); err != nil {
		return targetWriting{}, err
	}
	protocolVersion, err := requireString(object, "target", "protocol_version")
	if err != nil {
		return targetWriting{}, err
	}
	rulebook, _, err := optionalString(object, "target", "rulebook")
	if err != nil {
		return targetWriting{}, err
	}
	target := targetWriting{protocolVersion: protocolVersion, rulebook: rulebook, tree: object}
	bindingValue, declared := object["rulebook_binding"]
	if !declared {
		return target, nil
	}
	binding, err := parseRulebookBinding(bindingValue)
	if err != nil {
		return targetWriting{}, err
	}
	target.binding = binding
	return target, nil
}

func parseRulebookBinding(value any) (*spec.RulebookBinding, error) {
	object, err := requireObject(value, "target.rulebook_binding")
	if err != nil {
		return nil, err
	}
	if err := requireExactKeys(object, "target.rulebook_binding", "version", "surface", "values"); err != nil {
		return nil, err
	}
	if _, err := requireString(object, "target.rulebook_binding", "version"); err != nil {
		return nil, err
	}
	if surface, declared := object["surface"]; declared {
		if _, err := requireStringArray(map[string]any{"surface": surface}, "target.rulebook_binding", "surface"); err != nil {
			return nil, err
		}
	}
	if values, declared := object["values"]; declared {
		if err := parseValuesDescriptor(values); err != nil {
			return nil, err
		}
	}
	canonical, err := canonicalJSON(object)
	if err != nil {
		return nil, err
	}
	var binding spec.RulebookBinding
	if err := decodeClosed(canonical, &binding); err != nil {
		return nil, fmt.Errorf("%w: target.rulebook_binding: %v", ErrInput, err)
	}
	return &binding, nil
}

func parseValuesDescriptor(value any) error {
	object, err := requireObject(value, "target.rulebook_binding.values")
	if err != nil {
		return err
	}
	if err := requireExactKeys(object, "target.rulebook_binding.values", "abi", "readers"); err != nil {
		return err
	}
	if _, err := requireString(object, "target.rulebook_binding.values", "abi"); err != nil {
		return err
	}
	readers, err := requireArray(object, "target.rulebook_binding.values", "readers")
	if err != nil {
		return err
	}
	for index, entry := range readers {
		what := fmt.Sprintf("target.rulebook_binding.values.readers[%d]", index)
		reader, err := requireObject(entry, what)
		if err != nil {
			return err
		}
		if err := requireExactKeys(reader, what, "kind", "implementation", "version", "contract_digest"); err != nil {
			return err
		}
		for _, member := range []string{"kind", "implementation", "version", "contract_digest"} {
			if _, err := requireString(reader, what, member); err != nil {
				return err
			}
		}
	}
	return nil
}

// parseAddition reads one typed addition entry. Only the three kinds of this
// edition exist; a path, a replace, a delete, a selector or any other
// operation is an unknown kind and refuses here.
func parseAddition(value any, index int, owner string) (addition, error) {
	what := fmt.Sprintf("addition %d of %s", index, owner)
	object, err := requireObject(value, what)
	if err != nil {
		return addition{}, err
	}
	if err := requireExactKeys(object, what, "kind", "id", "declaration"); err != nil {
		return addition{}, err
	}
	kindText, err := requireString(object, what, "kind")
	if err != nil {
		return addition{}, err
	}
	id, err := requireString(object, what, "id")
	if err != nil {
		return addition{}, err
	}
	if id == "" {
		return addition{}, fmt.Errorf("%w: %s names an empty id", ErrInput, what)
	}
	declarationValue, err := requireMember(object, what, "declaration")
	if err != nil {
		return addition{}, err
	}
	declaration, err := requireObject(declarationValue, what+" declaration")
	if err != nil {
		return addition{}, err
	}
	switch AdditionKind(kindText) {
	case AdditionComponent:
		return parseComponentAddition(declaration, id, what)
	case AdditionArchetype:
		return parseArchetypeAddition(declaration, id, what)
	case AdditionInitialEntity:
		return parseInitialEntityAddition(declaration, id, what)
	default:
		return addition{}, fmt.Errorf("%w: %s names unknown addition kind %q", ErrInput, what, kindText)
	}
}

func parseComponentAddition(declaration map[string]any, id, what string) (addition, error) {
	if err := requireExactKeys(declaration, what+" declaration",
		"component_id", "kind", "minimum", "maximum", "enum", "default"); err != nil {
		return addition{}, err
	}
	componentID, err := requireString(declaration, what+" declaration", "component_id")
	if err != nil {
		return addition{}, err
	}
	if componentID != id {
		return addition{}, fmt.Errorf("%w: %s declares component_id %q under id %q",
			ErrInput, what, componentID, id)
	}
	if _, err := requireString(declaration, what+" declaration", "kind"); err != nil {
		return addition{}, err
	}
	for _, member := range []string{"minimum", "maximum"} {
		if _, declared := declaration[member]; declared {
			if _, err := requireInt64(declaration, what+" declaration", member); err != nil {
				return addition{}, err
			}
		}
	}
	if _, declared := declaration["enum"]; declared {
		if _, err := requireStringArray(declaration, what+" declaration", "enum"); err != nil {
			return addition{}, err
		}
	}
	if _, err := requireMember(declaration, what+" declaration", "default"); err != nil {
		return addition{}, err
	}
	_, typed, err := decodeDeclaration[spec.ComponentDeclaration](declaration, what)
	if err != nil {
		return addition{}, err
	}
	return addition{kind: AdditionComponent, id: id, declarationTree: declaration, component: &typed}, nil
}

func parseArchetypeAddition(declaration map[string]any, id, what string) (addition, error) {
	if err := requireExactKeys(declaration, what+" declaration", "archetype_id", "required"); err != nil {
		return addition{}, err
	}
	archetypeID, err := requireString(declaration, what+" declaration", "archetype_id")
	if err != nil {
		return addition{}, err
	}
	if archetypeID != id {
		return addition{}, fmt.Errorf("%w: %s declares archetype_id %q under id %q",
			ErrInput, what, archetypeID, id)
	}
	if _, err := requireStringArray(declaration, what+" declaration", "required"); err != nil {
		return addition{}, err
	}
	_, typed, err := decodeDeclaration[spec.ArchetypeDeclaration](declaration, what)
	if err != nil {
		return addition{}, err
	}
	return addition{kind: AdditionArchetype, id: id, declarationTree: declaration, archetype: &typed}, nil
}

func parseInitialEntityAddition(declaration map[string]any, id, what string) (addition, error) {
	if err := requireExactKeys(declaration, what+" declaration",
		"entity_id", "archetype", "location", "components", "provenance"); err != nil {
		return addition{}, err
	}
	entityID, err := requireString(declaration, what+" declaration", "entity_id")
	if err != nil {
		return addition{}, err
	}
	if entityID != id {
		return addition{}, fmt.Errorf("%w: %s declares entity_id %q under id %q",
			ErrInput, what, entityID, id)
	}
	for _, member := range []string{"archetype", "location", "provenance"} {
		if _, err := requireString(declaration, what+" declaration", member); err != nil {
			return addition{}, err
		}
	}
	componentsValue, err := requireMember(declaration, what+" declaration", "components")
	if err != nil {
		return addition{}, err
	}
	components, err := requireObject(componentsValue, what+" declaration components")
	if err != nil {
		return addition{}, err
	}
	_, typed, err := decodeDeclaration[spec.InitialEntity](declaration, what)
	if err != nil {
		return addition{}, err
	}
	if len(typed.Components) != len(components) {
		return addition{}, fmt.Errorf("%w: %s declares components this reader cannot own one-for-one",
			ErrInput, what)
	}
	return addition{kind: AdditionInitialEntity, id: id, declarationTree: declaration, entity: &typed}, nil
}

// decodeDeclaration renders one validated declaration tree canonically and
// reads it into the covenant's own typed declaration, so the addition and the
// Realm it enters cannot disagree about a tag or a field.
func decodeDeclaration[T any](declaration map[string]any, what string) (json.RawMessage, T, error) {
	var typed T
	canonical, err := canonicalJSON(declaration)
	if err != nil {
		return nil, typed, err
	}
	if err := decodeClosed(canonical, &typed); err != nil {
		return nil, typed, fmt.Errorf("%w: %s declaration: %v", ErrInput, what, err)
	}
	return canonical, typed, nil
}

// decodeClosed reads canonical bytes into one typed declaration, refusing an
// unknown member rather than folding it into a zero value.
func decodeClosed(canonical []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(canonical))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err == nil {
		return fmt.Errorf("declaration carries trailing content")
	}
	return nil
}

// arrangeChain proves the closure is exactly one finite chain: one base, each
// overlay naming a package the closure holds, no package claimed by two
// overlays, and no package left unreachable from the base.
func arrangeChain(statements []*packageStatement) (*packageStatement, []*packageStatement, *packageStatement, error) {
	byID := make(map[spec.Hash]*packageStatement, len(statements))
	var base *packageStatement
	for _, statement := range statements {
		if _, duplicate := byID[statement.id]; duplicate {
			return nil, nil, nil, fmt.Errorf("%w: package identity %s is captured twice",
				ErrInput, statement.id)
		}
		byID[statement.id] = statement
		if statement.kind == KindBase {
			if base != nil {
				return nil, nil, nil, fmt.Errorf("%w: the closure names two base packages (%s and %s)",
					ErrInput, base.id, statement.id)
			}
			base = statement
		}
	}
	if base == nil {
		return nil, nil, nil, fmt.Errorf("%w: the closure names no base package", ErrInput)
	}

	successor := make(map[spec.Hash]*packageStatement, len(statements))
	for _, statement := range statements {
		if statement.kind != KindOverlay {
			continue
		}
		predecessor, held := byID[statement.basePackageID]
		if !held {
			return nil, nil, nil, fmt.Errorf("%w: package %s declares base package %s, which the closure does not hold",
				ErrInput, statement.id, statement.basePackageID)
		}
		_ = predecessor
		if claimed, twice := successor[statement.basePackageID]; twice {
			return nil, nil, nil, fmt.Errorf(
				"%w: packages %s and %s both declare base package %s; this edition reads one chain, not a branching graph",
				ErrInput, claimed.id, statement.id, statement.basePackageID)
		}
		successor[statement.basePackageID] = statement
	}

	// Walk the chain from the base. The walk names it a chain because it
	// cannot loop: every step goes to the one overlay claiming the current
	// package, and no overlay can appear twice, since each names exactly one
	// base. A package also cannot name itself, directly or transitively,
	// because its identity includes the base edge it declares - naming a base
	// changes the name that would have to match. The reachability count below
	// is therefore what refuses a closure that is not one chain, and it
	// refuses a cycle with the packages it cannot reach.
	overlays := make([]*packageStatement, 0, len(statements))
	position := base
	for {
		next, held := successor[position.id]
		if !held {
			break
		}
		overlays = append(overlays, next)
		position = next
	}
	if len(overlays)+1 != len(statements) {
		return nil, nil, nil, fmt.Errorf(
			"%w: the closure holds %d packages but only %d are reachable from its base; this edition refuses unreachable packages",
			ErrInput, len(statements), len(overlays)+1)
	}
	return base, overlays, position, nil
}
