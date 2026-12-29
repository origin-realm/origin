package spec

// This file performs the sealing rite. An aion claims an identity; the seal
// proves the claim. Two aions whose semantic content differs by so much as one
// declared millimetre MUST NOT share a seal, and two encodings of the same
// semantic content MUST share one.
//
// Canonical rendering must not depend on the clock, the filesystem, map
// iteration order, or floating point.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ZeroDigest is the seal an aion wears while its own seal is being computed.
// Blanking the field keeps the content hash out of its own input.
const ZeroDigest Hash = "sha256:0000000000000000000000000000000000000000000000000000000000000000"

// CanonicalScripture renders one realm as the exact bytes the seal is taken
// over. The rendering is total and deterministic: declared field order,
// lexicographic map keys, canonical integer text, no insignificant whitespace,
// metadata declarations omitted, and the content hash blanked.
//
// The returned bytes are the aion's semantic identity. Callers that persist or
// transmit them are persisting meaning, not formatting.
func CanonicalScripture(realm Realm) ([]byte, error) {
	projected := realm
	projected.Identity.ContentHash = ZeroDigest

	tree, err := semanticTree(projected)
	if err != nil {
		return nil, err
	}
	if tree == nil {
		return nil, errors.New("canonical scripture: realm projected to nothing")
	}

	var scripture bytes.Buffer
	if err := writeCanonical(&scripture, tree); err != nil {
		return nil, err
	}
	return scripture.Bytes(), nil
}

// ComputeContentHash returns the content hash of the realm's canonical
// scripture, with its declared content hash blanked.
func ComputeContentHash(realm Realm) (Hash, error) {
	scripture, err := CanonicalScripture(realm)
	if err != nil {
		return "", err
	}
	return DigestOf(scripture), nil
}

// VerifyContentHash rejects any realm whose declared seal is not the seal its
// own content produces. An aion that misstates its identity is refused; it is
// not silently corrected, because a corrected aion is a different aion.
func VerifyContentHash(realm Realm) error {
	if err := sanctifyHash("identity content_hash", realm.Identity.ContentHash); err != nil {
		return err
	}
	computed, err := ComputeContentHash(realm)
	if err != nil {
		return err
	}
	if realm.Identity.ContentHash != computed {
		return fmt.Errorf(
			"identity content_hash %q does not seal this content (computed %q)",
			realm.Identity.ContentHash, computed)
	}
	return nil
}

// semanticTree projects a realm into the ordered value tree the canonical
// encoder consumes. Metadata declarations are dropped whole: a declaration
// marked metadata carries no executable meaning and MUST NOT influence the
// seal, or human annotation would change semantic identity.
//
// A declared past is not a thirteenth class and carries no DeclarationMark.
// When present and non-empty it is content and sits after the twelve classes,
// in declared slice order. Omission and an empty list emit no key, so existing
// scripture bytes do not move.
func semanticTree(realm Realm) (any, error) {
	classes := []struct {
		key  string
		mark DeclarationMark
		body any
	}{
		{"identity", realm.Identity.DeclarationMark, realm.Identity},
		{"genesis", realm.Genesis.DeclarationMark, realm.Genesis},
		{"ontology", realm.Ontology.DeclarationMark, realm.Ontology},
		{"space", realm.Space.DeclarationMark, realm.Space},
		{"verbs", realm.Verbs.DeclarationMark, realm.Verbs},
		{"laws", realm.Laws.DeclarationMark, realm.Laws},
		{"time", realm.Time.DeclarationMark, realm.Time},
		{"dynamics", realm.Dynamics.DeclarationMark, realm.Dynamics},
		{"observation", realm.Observation.DeclarationMark, realm.Observation},
		{"lifecycle", realm.Lifecycle.DeclarationMark, realm.Lifecycle},
		{"boundary", realm.Boundary.DeclarationMark, realm.Boundary},
		{"materialization", realm.Materialization.DeclarationMark, realm.Materialization},
	}

	ordered := make([]keyedValue, 0, len(classes)+1)
	for _, class := range classes {
		if !class.mark.Semantic {
			continue
		}
		value, err := reflectSemantic(class.body)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", class.key, err)
		}
		ordered = append(ordered, keyedValue{key: class.key, value: value})
	}
	if len(realm.Past) != 0 {
		value, err := reflectSemantic(realm.Past)
		if err != nil {
			return nil, fmt.Errorf("past: %w", err)
		}
		ordered = append(ordered, keyedValue{key: "past", value: value})
	}
	if len(ordered) == 0 {
		return nil, nil
	}
	return orderedObject(ordered), nil
}

// keyedValue is one entry of an object whose order is already decided.
type keyedValue struct {
	key   string
	value any
}

// orderedObject marks a slice of entries as an object whose key order is
// authoritative and MUST NOT be re-sorted by the encoder.
type orderedObject []keyedValue

// errOrderedObject is the named refusal when the walker is handed the
// encoder's own ordered-object form. That form is a product of reflection,
// not an input: re-walking it treats unexported entries as empty objects,
// so two different structs would share a seal.
var errOrderedObject = errors.New("canonical encoding refuses its own ordered object")

// writeCanonical emits one value in canonical form.
func writeCanonical(out *bytes.Buffer, value any) error {
	return writeCanonicalTree(out, value, true)
}

func writeCanonicalTree(out *bytes.Buffer, value any, allowOrderedObject bool) error {
	switch typed := value.(type) {
	case nil:
		out.WriteString("null")
		return nil
	case orderedObject:
		if !allowOrderedObject {
			return errOrderedObject
		}
		out.WriteByte('{')
		for index, entry := range typed {
			if index > 0 {
				out.WriteByte(',')
			}
			if err := writeCanonicalString(out, entry.key); err != nil {
				return err
			}
			out.WriteByte(':')
			if err := writeCanonicalTree(out, entry.value, allowOrderedObject); err != nil {
				return err
			}
		}
		out.WriteByte('}')
		return nil
	case map[string]any:
		if typed == nil {
			out.WriteString("null")
			return nil
		}
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out.WriteByte('{')
		for index, key := range keys {
			if index > 0 {
				out.WriteByte(',')
			}
			if err := writeCanonicalString(out, key); err != nil {
				return err
			}
			out.WriteByte(':')
			if err := writeCanonicalTree(out, typed[key], allowOrderedObject); err != nil {
				return err
			}
		}
		out.WriteByte('}')
		return nil
	case []any:
		if typed == nil {
			out.WriteString("null")
			return nil
		}
		out.WriteByte('[')
		for index, element := range typed {
			if index > 0 {
				out.WriteByte(',')
			}
			if err := writeCanonicalTree(out, element, allowOrderedObject); err != nil {
				return err
			}
		}
		out.WriteByte(']')
		return nil
	case string:
		return writeCanonicalString(out, typed)
	case bool:
		out.WriteString(strconv.FormatBool(typed))
		return nil
	case int64:
		var digits [20]byte
		out.Write(strconv.AppendInt(digits[:0], typed, 10))
		return nil
	case uint64:
		var digits [20]byte
		out.Write(strconv.AppendUint(digits[:0], typed, 10))
		return nil
	default:
		return fmt.Errorf("canonical encoding refuses value of type %T", value)
	}
}

// writeCanonicalString emits JSON string text with one fixed escaping choice,
// so that the same characters always produce the same bytes. Ill-formed UTF-8
// is refused rather than replaced: encoding/json.Marshal substitutes U+FFFD
// and reports no error, which would let two different byte sequences share a
// seal.
func writeCanonicalString(out *bytes.Buffer, text string) error {
	// Printable ASCII without JSON or HTML escapes can be emitted verbatim.
	// Do not write until every byte is known to qualify.
	index := 0
	for ; index < len(text); index++ {
		c := text[index]
		if c < ' ' || c >= 0x7f || c == '"' || c == '\\' || c == '&' || c == '<' || c == '>' {
			break
		}
	}
	if index == len(text) {
		out.Grow(len(text) + 2)
		out.WriteByte('"')
		out.WriteString(text)
		out.WriteByte('"')
		return nil
	}

	if !utf8.ValidString(text) {
		return errors.New("canonical encoding refuses a string that is not UTF-8")
	}
	if err := json.NewEncoder(out).Encode(text); err != nil {
		return fmt.Errorf("canonical encoding rejects string: %w", err)
	}
	// Encode terminates each JSON value with a newline; canonical strings do not.
	out.Truncate(out.Len() - 1)
	return nil
}

// reflectSemantic walks one declaration and yields its canonical value tree.
//
// Declared struct field order is preserved, because the declaration order is
// itself part of the covenant's readable meaning. Maps are sorted by the
// encoder. Slices keep declared order: the protocol has no unordered
// collection whose element order is guaranteed insignificant, so re-sorting
// would silently equate two aions that a runtime may distinguish.
func reflectSemantic(subject any) (any, error) {
	return reflectValue(reflect.ValueOf(subject))
}

func reflectValue(value reflect.Value) (any, error) {
	if !value.IsValid() {
		return nil, nil
	}

	// An ordered object is this encoder's own product. Re-walking it treats
	// unexported entries as empty objects, so two different structs would
	// share a seal. The writer already spells this form; the walker refuses it.
	if value.Type() == orderedObjectType {
		return nil, errOrderedObject
	}

	// A raw value is opaque to the covenant's type system but not to the seal:
	// it is re-canonicalised so that whitespace and key order cannot alter
	// semantic identity.
	if value.Type() == rawMessageType {
		return reflectRaw(value.Bytes())
	}

	// A numeral that crossed a JSON boundary arrives as json.Number. It is
	// judged exactly as a numeral inside raw scripture is judged: whole numbers
	// become integers, and any other numeral is refused, because the seal
	// admits no rounding decision.
	if value.Type() == jsonNumberType {
		return reflectDecoded(value.Interface())
	}

	switch value.Kind() {
	case reflect.Pointer, reflect.Interface:
		if value.IsNil() {
			return nil, nil
		}
		return reflectValue(value.Elem())

	case reflect.Struct:
		return reflectStruct(value)

	case reflect.Slice, reflect.Array:
		if value.Kind() == reflect.Slice && value.IsNil() {
			return nil, nil
		}
		elements := make([]any, 0, value.Len())
		for index := 0; index < value.Len(); index++ {
			element, err := reflectValue(value.Index(index))
			if err != nil {
				return nil, err
			}
			elements = append(elements, element)
		}
		return elements, nil

	case reflect.Map:
		if value.IsNil() {
			return nil, nil
		}
		entries := make(map[string]any, value.Len())
		for _, key := range value.MapKeys() {
			if key.Kind() != reflect.String {
				return nil, fmt.Errorf("canonical encoding refuses map key of kind %s", key.Kind())
			}
			if !utf8.ValidString(key.String()) {
				return nil, errors.New("canonical encoding refuses a string that is not UTF-8")
			}
			entry, err := reflectValue(value.MapIndex(key))
			if err != nil {
				return nil, err
			}
			entries[key.String()] = entry
		}
		return entries, nil

	case reflect.String:
		if !utf8.ValidString(value.String()) {
			return nil, errors.New("canonical encoding refuses a string that is not UTF-8")
		}
		return value.String(), nil

	case reflect.Bool:
		return value.Bool(), nil

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return value.Int(), nil

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return value.Uint(), nil

	case reflect.Float32, reflect.Float64:
		// Semantic content forbids floating point. Refusing here
		// keeps the seal from depending on a rounding decision.
		return nil, errors.New("canonical encoding refuses floating point in semantic content")

	default:
		return nil, fmt.Errorf("canonical encoding refuses value of kind %s", value.Kind())
	}
}

// reflectStruct flattens embedded declarations and honours the same json tags
// the wire decoder honours, so that the seal is taken over the wire's meaning
// rather than over Go's field names.
func reflectStruct(value reflect.Value) (any, error) {
	ordered := make([]keyedValue, 0, value.NumField())
	structure := value.Type()

	for index := 0; index < structure.NumField(); index++ {
		field := structure.Field(index)
		if field.PkgPath != "" {
			continue
		}

		tag := field.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, options, _ := strings.Cut(tag, ",")

		// Embedded structs without a json name are inlined, matching
		// encoding/json. DeclarationMark reaches the seal this way.
		if field.Anonymous && name == "" {
			inlined, err := reflectValue(value.Field(index))
			if err != nil {
				return nil, err
			}
			nested, ok := inlined.(orderedObject)
			if !ok {
				return nil, fmt.Errorf("embedded field %s did not project to an object", field.Name)
			}
			ordered = append(ordered, nested...)
			continue
		}
		if name == "" {
			name = field.Name
		}

		if strings.Contains(options, "omitempty") && isEmptyValue(value.Field(index)) {
			continue
		}

		projected, err := reflectValue(value.Field(index))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		ordered = append(ordered, keyedValue{key: name, value: projected})
	}
	return orderedObject(ordered), nil
}

// reflectRaw re-reads opaque content so that its canonical form, not its
// authored form, reaches the seal. Numbers are read as text and admitted only
// if they are integers. Strings
// are admitted only as sequences of Unicode scalar values: encoding/json
// replaces both an ill-formed octet and a lone surrogate escape with U+FFFD
// and reports no error, which would let two different writings share a seal.
func reflectRaw(raw []byte) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if !utf8.Valid(raw) {
		return nil, errors.New("canonical encoding refuses a string that is not UTF-8")
	}
	if err := refuseJSONLoneSurrogates(raw); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()

	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return nil, fmt.Errorf("canonical encoding rejects opaque value: %w", err)
	}
	if err := rejectTrailingJSON(decoder); err != nil {
		return nil, err
	}
	return reflectDecoded(decoded)
}

// RefuseNonScalarJSON refuses JSON text whose strings are not sequences of
// Unicode scalar values. encoding/json replaces both an ill-formed octet and
// a lone surrogate escape with U+FFFD and reports no error; two different
// writings would then share a seal once those strings are encoded. The check
// belongs wherever JSON is decoded into a value the seal will later take.
func RefuseNonScalarJSON(raw []byte) error {
	if !utf8.Valid(raw) {
		return errors.New("canonical encoding refuses a string that is not UTF-8")
	}
	return refuseJSONLoneSurrogates(raw)
}

var errNonScalarJSONString = errors.New("canonical encoding refuses a string that is not a sequence of Unicode scalar values")

// refuseJSONLoneSurrogates walks every JSON string — keys and values — and
// refuses a \u escape that names a UTF-16 surrogate which is not half of a
// pair. The document is assumed already valid UTF-8; utf8.Valid cannot see
// this case, because {"m":"\ud800"} is ASCII.
func refuseJSONLoneSurrogates(raw []byte) error {
	for i := 0; i < len(raw); {
		if raw[i] != '"' {
			i++
			continue
		}
		next, err := scanJSONStringForLoneSurrogates(raw, i)
		if err != nil {
			return err
		}
		i = next
	}
	return nil
}

func scanJSONStringForLoneSurrogates(raw []byte, i int) (int, error) {
	i++
	for i < len(raw) {
		if raw[i] == '"' {
			return i + 1, nil
		}
		if raw[i] != '\\' {
			i++
			continue
		}
		if i+1 >= len(raw) {
			return len(raw), nil
		}
		if raw[i+1] != 'u' {
			i += 2
			continue
		}
		if i+6 > len(raw) {
			return len(raw), nil
		}
		unit, ok := parseJSONHex4(raw[i+2 : i+6])
		if !ok {
			i += 2
			continue
		}
		i += 6
		switch {
		case unit >= 0xD800 && unit <= 0xDBFF:
			if i+6 > len(raw) || raw[i] != '\\' || raw[i+1] != 'u' {
				return 0, errNonScalarJSONString
			}
			low, lowOK := parseJSONHex4(raw[i+2 : i+6])
			if !lowOK || low < 0xDC00 || low > 0xDFFF {
				return 0, errNonScalarJSONString
			}
			i += 6
		case unit >= 0xDC00 && unit <= 0xDFFF:
			return 0, errNonScalarJSONString
		}
	}
	return len(raw), nil
}

func parseJSONHex4(digits []byte) (uint16, bool) {
	if len(digits) < 4 {
		return 0, false
	}
	var unit uint16
	for _, digit := range digits[:4] {
		var nibble uint16
		switch {
		case digit >= '0' && digit <= '9':
			nibble = uint16(digit - '0')
		case digit >= 'a' && digit <= 'f':
			nibble = uint16(digit-'a') + 10
		case digit >= 'A' && digit <= 'F':
			nibble = uint16(digit-'A') + 10
		default:
			return 0, false
		}
		unit = unit<<4 | nibble
	}
	return unit, true
}

func reflectDecoded(decoded any) (any, error) {
	switch typed := decoded.(type) {
	case nil, bool, string:
		return typed, nil
	case json.Number:
		integer, err := strconv.ParseInt(typed.String(), 10, 64)
		if err == nil {
			return integer, nil
		}
		unsigned, err := strconv.ParseUint(typed.String(), 10, 64)
		if err == nil {
			return unsigned, nil
		}
		return nil, fmt.Errorf("canonical encoding refuses non-integer number %q", typed.String())
	case []any:
		elements := make([]any, 0, len(typed))
		for _, element := range typed {
			projected, err := reflectDecoded(element)
			if err != nil {
				return nil, err
			}
			elements = append(elements, projected)
		}
		return elements, nil
	case map[string]any:
		// Only reflectRaw's decoder produces maps for this walk.
		for key, element := range typed {
			projected, err := reflectDecoded(element)
			if err != nil {
				return nil, err
			}
			typed[key] = projected
		}
		return typed, nil
	default:
		return nil, fmt.Errorf("canonical encoding refuses opaque value of type %T", decoded)
	}
}

func isEmptyValue(value reflect.Value) bool {
	switch value.Kind() {
	case reflect.String, reflect.Slice, reflect.Map, reflect.Array:
		return value.Len() == 0
	case reflect.Bool:
		return !value.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return value.Int() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return value.Uint() == 0
	case reflect.Pointer, reflect.Interface:
		return value.IsNil()
	default:
		return false
	}
}

var rawMessageType = reflect.TypeOf(json.RawMessage(nil))

var jsonNumberType = reflect.TypeOf(json.Number("0"))

var orderedObjectType = reflect.TypeOf(orderedObject(nil))
