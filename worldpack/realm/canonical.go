package realm

// This file is the door through which one package statement becomes bytes this
// covenant will seal, and it is deliberately narrow.
//
// A package identity is only as exact as the reading it is taken over, so the
// reading refuses everything the covenant's own encoder would have to round:
// ill-formed UTF-8, a string that is not a sequence of Unicode scalar values,
// a duplicate key, a key whose spelling differs from the one the grammar
// names, a value this machine cannot render exactly, a document that carries
// two JSON values or a second one after the first, and a document whose size,
// nesting or node count is beyond the finite bounds below.
//
// The bytes a statement seals are not its authored bytes. They are the render
// spec.CanonicalBytes produces over the parsed tree: compact UTF-8, object
// keys in ascending byte order, exact integers, and the same string escaping
// the Realm seal already uses. Two statements that differ only in whitespace,
// key order or the order of their additions therefore seal to one identity,
// and that is the intended reading of a package whose additions are a set.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"unicode/utf8"

	"github.com/origin-realm/origin/proto/spec"
)

// Finite engineering bounds. They are limits on what this wrapper will read,
// not measurements of this machine and not a claim about the raw transport
// doors that existed before this package: an unquestioned Realm remains
// readable through its own entry points exactly as before.
const (
	// LimitStatementBytes caps one package statement, raw and canonical.
	LimitStatementBytes = 1 << 20
	// LimitRealmBytes caps one raw base Realm and one emitted resolved Realm.
	LimitRealmBytes = 8 << 20
	// LimitClosureBytes caps the aggregate captured input of one resolution.
	LimitClosureBytes = 16 << 20
	// LimitChainNodes caps the statement nodes one closure may hold.
	LimitChainNodes = 32
	// LimitAdditions caps the additions one whole closure may carry.
	LimitAdditions = 4096
	// LimitJSONDepth caps nesting in one captured input.
	LimitJSONDepth = 64
	// LimitJSONNodes caps value and member nodes in one captured input. Every
	// JSON value counts one node and every object member counts one more.
	LimitJSONNodes = 100000
)

// The bounds the reader actually consults. They hold the constants above
// unless a test in this package lowers them to reach a boundary without
// allocating a buffer of the limit's size.
var (
	limitStatementBytes = LimitStatementBytes
	// limitCanonicalStatementBytes bounds what one statement renders to, which
	// is not the buffer that arrived: escaping longer characters makes the
	// canonical form larger than the raw one, and a statement whose raw bytes
	// fit their ceiling can still render past it. It holds the same contract
	// ceiling (1MiB raw and canonical per statement).
	limitCanonicalStatementBytes = LimitStatementBytes
	limitRealmBytes              = LimitRealmBytes
	limitClosureBytes            = LimitClosureBytes
	limitChainNodes              = LimitChainNodes
	limitAdditions               = LimitAdditions
	limitJSONDepth               = LimitJSONDepth
	limitJSONNodes               = LimitJSONNodes
)

// decodeBoundedJSON reads one JSON document under the bounded, closed reading
// this package promises: size, depth and node count first, then the grammar.
func decodeBoundedJSON(raw []byte, limit int, what string) (any, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: %s is empty", ErrInput, what)
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("%w: %s is %d bytes, over the %d-byte ceiling", ErrLimit, what, len(raw), limit)
	}
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("%w: %s is not valid UTF-8", ErrInput, what)
	}
	if err := spec.RefuseNonScalarJSON(raw); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrInput, what, err)
	}
	reader := &jsonReader{raw: raw, maxDepth: limitJSONDepth, maxNodes: limitJSONNodes}
	value, err := reader.readValue(0)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	reader.skipSpace()
	if reader.at != len(raw) {
		return nil, fmt.Errorf("%w: %s carries trailing content after its first JSON value", ErrInput, what)
	}
	if err := refuseJSONNull(value); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return value, nil
}

// refuseJSONNull walks one parsed document and refuses every JSON null. The
// new grammar has no nullable slot: a member is either written or omitted, and
// null-as-omitted is exactly the widening this dialect refuses.
func refuseJSONNull(value any) error {
	switch typed := value.(type) {
	case nil:
		return fmt.Errorf("%w: null is not a member of this grammar, in any slot", ErrInput)
	case []any:
		for index, element := range typed {
			if err := refuseJSONNull(element); err != nil {
				return fmt.Errorf("element %d: %w", index, err)
			}
		}
	case map[string]any:
		for key, element := range typed {
			if err := refuseJSONNull(element); err != nil {
				return fmt.Errorf("member %q: %w", key, err)
			}
		}
	}
	return nil
}

// canonicalJSON renders one parsed tree as the exact bytes a package identity
// seals. The renderer is the covenant's own, so a package and a Realm cannot
// disagree about escaping, integer text or key order.
func canonicalJSON(value any) ([]byte, error) {
	canonical, err := spec.CanonicalBytes(value)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot render canonical package bytes: %v", ErrInput, err)
	}
	return canonical, nil
}

// jsonReader is a small recursive-descent JSON reader. It exists rather than
// encoding/json because the refusals this grammar needs - duplicate keys,
// depth, node counts, exact integer text, and a member-key spelling that is
// discarded rather than case-folded - are not all observable through that
// package's decoder.
type jsonReader struct {
	raw      []byte
	at       int
	nodes    int
	maxDepth int
	maxNodes int
}

func (r *jsonReader) fail(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(format, args...))
}

func (r *jsonReader) skipSpace() {
	for r.at < len(r.raw) {
		switch r.raw[r.at] {
		case ' ', '\t', '\n', '\r':
			r.at++
		default:
			return
		}
	}
}

func (r *jsonReader) readValue(depth int) (any, error) {
	if depth > r.maxDepth {
		return nil, fmt.Errorf("%w: JSON nesting is deeper than %d levels", ErrLimit, r.maxDepth)
	}
	r.nodes++
	if r.nodes > r.maxNodes {
		return nil, fmt.Errorf("%w: JSON carries more than %d value/member nodes", ErrLimit, r.maxNodes)
	}
	r.skipSpace()
	if r.at >= len(r.raw) {
		return nil, r.fail("JSON text ended before a value")
	}
	switch char := r.raw[r.at]; {
	case char == '{':
		return r.readObject(depth)
	case char == '[':
		return r.readArray(depth)
	case char == '"':
		return r.readString()
	case char == 't':
		return r.readKeyword("true", true)
	case char == 'f':
		return r.readKeyword("false", false)
	default:
		return r.readNumber()
	}
}

func (r *jsonReader) readKeyword(word string, value any) (any, error) {
	if !bytes.HasPrefix(r.raw[r.at:], []byte(word)) {
		return nil, r.fail("JSON text is not a value this grammar reads")
	}
	r.at += len(word)
	return value, nil
}

func (r *jsonReader) readObject(depth int) (any, error) {
	r.at++ // '{'
	object := make(map[string]any)
	seen := make(map[string]struct{})
	r.skipSpace()
	if r.at < len(r.raw) && r.raw[r.at] == '}' {
		r.at++
		return object, nil
	}
	for {
		r.skipSpace()
		if r.at >= len(r.raw) || r.raw[r.at] != '"' {
			return nil, r.fail("object member does not begin with a string key")
		}
		key, err := r.readString()
		if err != nil {
			return nil, err
		}
		name := key.(string)
		if _, duplicate := seen[name]; duplicate {
			return nil, r.fail("object key %q is written twice", name)
		}
		seen[name] = struct{}{}
		r.nodes++
		if r.nodes > r.maxNodes {
			return nil, fmt.Errorf("%w: JSON carries more than %d value/member nodes", ErrLimit, r.maxNodes)
		}
		r.skipSpace()
		if r.at >= len(r.raw) || r.raw[r.at] != ':' {
			return nil, r.fail("object member %q is not followed by a colon", name)
		}
		r.at++
		value, err := r.readValue(depth + 1)
		if err != nil {
			return nil, err
		}
		object[name] = value
		r.skipSpace()
		if r.at >= len(r.raw) {
			return nil, r.fail("object is not closed")
		}
		switch r.raw[r.at] {
		case ',':
			r.at++
		case '}':
			r.at++
			return object, nil
		default:
			return nil, r.fail("object member is not followed by a comma or a closing brace")
		}
	}
}

func (r *jsonReader) readArray(depth int) (any, error) {
	r.at++ // '['
	elements := []any{}
	r.skipSpace()
	if r.at < len(r.raw) && r.raw[r.at] == ']' {
		r.at++
		return elements, nil
	}
	for {
		element, err := r.readValue(depth + 1)
		if err != nil {
			return nil, err
		}
		elements = append(elements, element)
		r.skipSpace()
		if r.at >= len(r.raw) {
			return nil, r.fail("array is not closed")
		}
		switch r.raw[r.at] {
		case ',':
			r.at++
		case ']':
			r.at++
			return elements, nil
		default:
			return nil, r.fail("array element is not followed by a comma or a closing bracket")
		}
	}
}

func (r *jsonReader) readString() (any, error) {
	start := r.at
	r.at++ // '"'
	for r.at < len(r.raw) {
		switch r.raw[r.at] {
		case '\\':
			r.at += 2
			continue
		case '"':
			r.at++
			var decoded string
			if err := json.Unmarshal(r.raw[start:r.at], &decoded); err != nil {
				return nil, r.fail("string is not readable: %v", err)
			}
			return decoded, nil
		default:
			r.at++
		}
	}
	return nil, r.fail("string is not closed")
}

// readNumber reads exactly the integer spellings JSON admits and this machine
// can render without a rounding decision.
//
// The lexical grammar is JSON's own: an optional minus sign followed by either
// one zero or one non-zero digit and further digits. A leading zero - 07, 00,
// -01, -00 - is not a JSON number at all, so it is refused here rather than
// quietly read as the integer it resembles: a scalar conversion is not a
// grammar, and admitting one would seal a document no JSON reader must accept.
//
// A fraction, an exponent and a negative zero refuse for the second reason:
// they are spellings the encoder would have to round or rewrite.
func (r *jsonReader) readNumber() (any, error) {
	start := r.at
	if r.at < len(r.raw) && r.raw[r.at] == '-' {
		r.at++
	}
	if r.at >= len(r.raw) {
		return nil, r.fail("JSON text ended where a number was expected")
	}
	switch digit := r.raw[r.at]; {
	case digit == '0':
		r.at++
	case digit >= '1' && digit <= '9':
		r.at++
		for r.at < len(r.raw) && r.raw[r.at] >= '0' && r.raw[r.at] <= '9' {
			r.at++
		}
	default:
		return nil, r.fail("JSON text is not a value this grammar reads")
	}
	if r.at < len(r.raw) && r.raw[r.at] >= '0' && r.raw[r.at] <= '9' {
		return nil, r.fail("number %q carries a leading zero, which JSON does not read as a number", r.raw[start:r.at+1])
	}
	if r.at < len(r.raw) {
		switch r.raw[r.at] {
		case '.':
			return nil, r.fail("number %q is fractional; this grammar admits exact integers only", r.raw[start:r.at+1])
		case 'e', 'E':
			return nil, r.fail("number %q carries an exponent; this grammar admits exact integers only", r.raw[start:r.at+1])
		}
	}
	text := string(r.raw[start:r.at])
	if text == "-0" {
		return nil, r.fail("number %q is negative zero; it has no exact integer spelling here", text)
	}
	if text[0] == '-' {
		signed, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, r.fail("integer %q is outside the exact range this covenant seals", text)
		}
		return signed, nil
	}
	unsigned, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		return nil, r.fail("integer %q is outside the exact range this covenant seals", text)
	}
	return unsigned, nil
}

// The accessors below are the grammar's whole vocabulary. They name what they
// read and refuse everything else, so a statement either matches the closed
// shape or says which member did not.

func requireObject(value any, what string) (map[string]any, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: %s is not a JSON object", ErrInput, what)
	}
	return object, nil
}

func requireExactKeys(object map[string]any, what string, allowed ...string) error {
	permitted := make(map[string]struct{}, len(allowed))
	for _, key := range allowed {
		permitted[key] = struct{}{}
	}
	for key := range object {
		if _, ok := permitted[key]; !ok {
			return fmt.Errorf("%w: %s carries unknown member %q", ErrInput, what, key)
		}
	}
	return nil
}

func requireMember(object map[string]any, what, key string) (any, error) {
	value, present := object[key]
	if !present {
		return nil, fmt.Errorf("%w: %s lacks required member %q", ErrInput, what, key)
	}
	return value, nil
}

func requireString(object map[string]any, what, key string) (string, error) {
	value, err := requireMember(object, what, key)
	if err != nil {
		return "", err
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("%w: %s member %q is not a string", ErrInput, what, key)
	}
	return text, nil
}

func optionalString(object map[string]any, what, key string) (string, bool, error) {
	value, present := object[key]
	if !present {
		return "", false, nil
	}
	text, ok := value.(string)
	if !ok {
		return "", true, fmt.Errorf("%w: %s member %q is not a string", ErrInput, what, key)
	}
	return text, true, nil
}

func requireArray(object map[string]any, what, key string) ([]any, error) {
	value, err := requireMember(object, what, key)
	if err != nil {
		return nil, err
	}
	elements, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: %s member %q is not an array", ErrInput, what, key)
	}
	return elements, nil
}

func requireStringArray(object map[string]any, what, key string) ([]string, error) {
	elements, err := requireArray(object, what, key)
	if err != nil {
		return nil, err
	}
	values := make([]string, 0, len(elements))
	for index, element := range elements {
		text, ok := element.(string)
		if !ok {
			return nil, fmt.Errorf("%w: %s member %q element %d is not a string", ErrInput, what, key, index)
		}
		values = append(values, text)
	}
	return values, nil
}

func requireInt64(object map[string]any, what, key string) (int64, error) {
	value, err := requireMember(object, what, key)
	if err != nil {
		return 0, err
	}
	switch typed := value.(type) {
	case int64:
		return typed, nil
	case uint64:
		if typed > math.MaxInt64 {
			return 0, fmt.Errorf("%w: %s member %q is an integer beyond the exact int64 range", ErrInput, what, key)
		}
		return int64(typed), nil
	default:
		return 0, fmt.Errorf("%w: %s member %q is not an integer", ErrInput, what, key)
	}
}

// sanitizeHash reads one lower-case SHA-256 commitment written the way every
// hash in this covenant is written.
func sanitizeHash(what, text string) (spec.Hash, error) {
	if len(text) != len("sha256:")+64 || text[:len("sha256:")] != "sha256:" {
		return "", fmt.Errorf("%w: %s %q is not a sha256: commitment", ErrIdentity, what, text)
	}
	for _, char := range text[len("sha256:"):] {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return "", fmt.Errorf("%w: %s %q is not lower-case hexadecimal", ErrIdentity, what, text)
		}
	}
	return spec.Hash(text), nil
}
