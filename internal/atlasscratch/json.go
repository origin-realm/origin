package atlasscratch

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
)

// parse rejects duplicate keys before a map can erase them. The archived
// Python verifier rejected them through exact canonical-byte comparison.
func parse(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	v, err := parseValue(d, 0)
	if err != nil {
		return nil, err
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, errors.New("trailing JSON value")
	}
	return v, nil
}

func parseValue(d *json.Decoder, depth int) (any, error) {
	if depth > 256 {
		return nil, errors.New("JSON nesting too deep")
	}
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	delim, compound := token.(json.Delim)
	if !compound {
		return token, nil
	}
	switch delim {
	case '{':
		obj := map[string]any{}
		for d.More() {
			token, err := d.Token()
			if err != nil {
				return nil, err
			}
			key, ok := token.(string)
			if !ok {
				return nil, errors.New("object key is not a string")
			}
			if _, exists := obj[key]; exists {
				return nil, errors.New("duplicate key")
			}
			value, err := parseValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			obj[key] = value
		}
		if close, err := d.Token(); err != nil || close != json.Delim('}') {
			return nil, errors.New("missing object close")
		}
		return obj, nil
	case '[':
		list := []any{}
		for d.More() {
			value, err := parseValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		if close, err := d.Token(); err != nil || close != json.Delim(']') {
			return nil, errors.New("missing array close")
		}
		return list, nil
	default:
		return nil, errors.New("unexpected delimiter")
	}
}

// canonical matches the old Python writer's json.dumps(sort_keys=True,
// ensure_ascii=False,separators=(",",":"),allow_nan=False). In particular,
// Go's default HTML and U+2028 escaping and exponent thresholds differ.
func canonical(value any) ([]byte, error) {
	var out bytes.Buffer
	if err := writeValue(&out, value); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func writeValue(out *bytes.Buffer, value any) error {
	switch v := value.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		out.WriteString(strconv.FormatBool(v))
	case string:
		writeString(out, v)
	case json.Number:
		number, err := pythonNumber(v)
		if err != nil {
			return err
		}
		out.WriteString(number)
	case []string:
		out.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				out.WriteByte(',')
			}
			writeString(out, item)
		}
		out.WriteByte(']')
	case []any:
		out.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := writeValue(out, item); err != nil {
				return err
			}
		}
		out.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			writeString(out, key)
			out.WriteByte(':')
			if err := writeValue(out, v[key]); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	default:
		return errors.New("unsupported canonical JSON value")
	}
	return nil
}

func writeString(out *bytes.Buffer, value string) {
	const digits = "0123456789abcdef"
	out.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			if r < 32 {
				out.WriteString(`\u00`)
				out.WriteByte(digits[r>>4])
				out.WriteByte(digits[r&15])
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
}

func pythonNumber(n json.Number) (string, error) {
	text := string(n)
	if !strings.ContainsAny(text, ".eE") {
		if text == "-0" {
			return "0", nil
		}
		return text, nil // Python integers retain arbitrary precision.
	}
	f, err := n.Float64()
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return "", errors.New("non-finite number")
	}
	scientific := strconv.FormatFloat(f, 'e', -1, 64)
	e := strings.LastIndexByte(scientific, 'e')
	exponent, err := strconv.Atoi(scientific[e+1:])
	if err != nil {
		return "", err
	}
	if exponent < -4 || exponent >= 16 {
		return scientific, nil
	}
	fixed := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(fixed, ".") {
		fixed += ".0"
	}
	return fixed, nil
}
