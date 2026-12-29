package bridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
)

// WireError distinguishes strict JSON failures that adapters can map to an
// input error. Code has the stable machine-readable values documented here.
type WireError struct {
	Code string
}

func (err *WireError) Error() string { return fmt.Sprintf("%v: %s", ErrInvalidWire, err.Code) }
func (err *WireError) Unwrap() error { return ErrInvalidWire }

const maxJSONDepth = 256

// CanonicalJSON implements the bridge's RFC 8785 serialization profile. The
// profile additionally rejects binary64 integers outside the exact interoperable
// range and limits nesting. The decoder rejects duplicate names, invalid UTF-8,
// unpaired surrogates, and multiple top-level values before emitting bytes.
func CanonicalJSON(input []byte) ([]byte, error) {
	return canonicalJSON(input, appendBinary64)
}

type numberEncoder func([]byte, json.Number) ([]byte, error)

func canonicalJSON(input []byte, encodeNumber numberEncoder) ([]byte, error) {
	if err := validateJSONText(input); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.UseNumber()
	result, err := appendCanonicalValue(nil, decoder, 0, encodeNumber)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, &WireError{Code: "trailing_data"}
	}
	return result, nil
}

func appendCanonicalValue(out []byte, decoder *json.Decoder, depth int, encodeNumber numberEncoder) ([]byte, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, &WireError{Code: "invalid_json"}
	}
	switch value := token.(type) {
	case string:
		return appendJSONString(out, value), nil
	case nil:
		return append(out, "null"...), nil
	case bool:
		return strconv.AppendBool(out, value), nil
	case json.Number:
		return encodeNumber(out, value)
	case json.Delim:
		if depth >= maxJSONDepth {
			return nil, &WireError{Code: "nesting_limit"}
		}
		switch value {
		case '[':
			return appendCanonicalArray(out, decoder, depth+1, encodeNumber)
		case '{':
			return appendCanonicalObject(out, decoder, depth+1, encodeNumber)
		}
	}
	return nil, &WireError{Code: "invalid_json"}
}

func appendBinary64(out []byte, value json.Number) ([]byte, error) {
	number, err := value.Float64()
	if err != nil || math.IsInf(number, 0) || math.IsNaN(number) {
		return nil, &WireError{Code: "non_finite"}
	}
	if math.Trunc(number) == number && math.Abs(number) > (1<<53)-1 {
		return nil, &WireError{Code: "unsafe_integer"}
	}
	if number == 0 {
		return append(out, '0'), nil
	}
	// encoding/json uses the ECMAScript cutoffs and shortest decimal
	// spelling for nonzero binary64 values in the bridge profile.
	raw, err := json.Marshal(number)
	return append(out, raw...), err
}

func appendCanonicalArray(out []byte, decoder *json.Decoder, depth int, encodeNumber numberEncoder) ([]byte, error) {
	out = append(out, '[')
	first := true
	for decoder.More() {
		if !first {
			out = append(out, ',')
		}
		first = false
		var err error
		out, err = appendCanonicalValue(out, decoder, depth, encodeNumber)
		if err != nil {
			return nil, err
		}
	}
	if err := consumeDelimiter(decoder, ']'); err != nil {
		return nil, err
	}
	return append(out, ']'), nil
}

type jsonMember struct {
	key   string
	order []uint16
	value []byte
}

func appendCanonicalObject(out []byte, decoder *json.Decoder, depth int, encodeNumber numberEncoder) ([]byte, error) {
	var members []jsonMember
	seen := make(map[string]struct{})
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return nil, &WireError{Code: "invalid_json"}
		}
		if _, duplicate := seen[key]; duplicate {
			return nil, &WireError{Code: "duplicate_key"}
		}
		seen[key] = struct{}{}
		value, err := appendCanonicalValue(nil, decoder, depth, encodeNumber)
		if err != nil {
			return nil, err
		}
		members = append(members, jsonMember{key: key, order: utf16.Encode([]rune(key)), value: value})
	}
	if err := consumeDelimiter(decoder, '}'); err != nil {
		return nil, err
	}
	slices.SortFunc(members, func(left, right jsonMember) int {
		return slices.Compare(left.order, right.order)
	})
	out = append(out, '{')
	for index, member := range members {
		if index > 0 {
			out = append(out, ',')
		}
		out = appendJSONString(out, member.key)
		out = append(out, ':')
		out = append(out, member.value...)
	}
	return append(out, '}'), nil
}

func consumeDelimiter(decoder *json.Decoder, want json.Delim) error {
	if token, err := decoder.Token(); err != nil || token != want {
		return &WireError{Code: "invalid_json"}
	}
	return nil
}

func appendJSONString(out []byte, value string) []byte {
	const hex = "0123456789abcdef"
	out = append(out, '"')
	for index := range len(value) {
		current := value[index]
		switch current {
		case '"', '\\':
			out = append(out, '\\', current)
		case '\b':
			out = append(out, '\\', 'b')
		case '\f':
			out = append(out, '\\', 'f')
		case '\n':
			out = append(out, '\\', 'n')
		case '\r':
			out = append(out, '\\', 'r')
		case '\t':
			out = append(out, '\\', 't')
		default:
			if current < 0x20 {
				out = append(out, '\\', 'u', '0', '0', hex[current>>4], hex[current&0xf])
			} else {
				out = append(out, current)
			}
		}
	}
	return append(out, '"')
}

// encoding/json replaces malformed surrogate escapes by U+FFFD. Preflight the
// source strings so the bridge can distinguish replacement from a real U+FFFD.
func validateJSONText(input []byte) error {
	if !utf8.Valid(input) {
		return &WireError{Code: "invalid_utf8"}
	}
	inString := false
	for index := 0; index < len(input); index++ {
		current := input[index]
		if current == '"' {
			inString = !inString
			continue
		}
		if !inString {
			if isNonFiniteStart(input, index) {
				return &WireError{Code: "non_finite"}
			}
			continue
		}
		if current < 0x20 {
			return &WireError{Code: "invalid_json"}
		}
		if current != '\\' {
			continue
		}
		index++
		if index >= len(input) || input[index] != 'u' {
			continue
		}
		first, ok := hexUnit(input[index+1:])
		if !ok {
			return &WireError{Code: "invalid_json"}
		}
		index += 4
		switch {
		case first >= 0xd800 && first <= 0xdbff:
			next := input[index+1:]
			if len(next) < 6 || next[0] != '\\' || next[1] != 'u' {
				return &WireError{Code: "lone_surrogate"}
			}
			second, ok := hexUnit(next[2:])
			if !ok || second < 0xdc00 || second > 0xdfff {
				return &WireError{Code: "lone_surrogate"}
			}
			index += 6
		case first >= 0xdc00 && first <= 0xdfff:
			return &WireError{Code: "lone_surrogate"}
		}
	}
	return nil
}

func hexUnit(raw []byte) (uint64, bool) {
	if len(raw) < 4 {
		return 0, false
	}
	var unit uint64
	for _, digit := range raw[:4] {
		var nibble byte
		switch {
		case digit >= '0' && digit <= '9':
			nibble = digit - '0'
		case digit >= 'a' && digit <= 'f':
			nibble = digit - 'a' + 10
		case digit >= 'A' && digit <= 'F':
			nibble = digit - 'A' + 10
		default:
			return 0, false
		}
		unit = unit<<4 | uint64(nibble)
	}
	return unit, true
}

func isNonFiniteStart(raw []byte, offset int) bool {
	if offset > 0 && !bytes.ContainsRune([]byte(" \t\r\n:[,"), rune(raw[offset-1])) {
		return false
	}
	next := raw[offset:]
	switch next[0] {
	case 'N':
		return bytes.HasPrefix(next, []byte("NaN"))
	case 'I':
		return bytes.HasPrefix(next, []byte("Infinity"))
	case '-':
		return bytes.HasPrefix(next, []byte("-Infinity"))
	}
	return false
}

func marshalCanonical(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidWire, err)
	}
	return CanonicalJSON(raw)
}
