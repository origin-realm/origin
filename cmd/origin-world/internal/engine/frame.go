package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"unicode/utf8"

	"go.starlark.net/starlark"
)

func readFrame(frame []byte) (starlark.Value, error) {
	if len(frame) > maxFrame || !utf8.Valid(frame) {
		return nil, fmt.Errorf("must be UTF-8 and at most %d bytes", maxFrame)
	}
	dec := json.NewDecoder(bytes.NewReader(frame))
	dec.UseNumber()
	value, err := readJSON(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, ok := value.(*starlark.Dict); !ok {
		return nil, fmt.Errorf("expected JSON object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("unexpected data after JSON object")
	}
	value.Freeze()
	return value, nil
}

func readJSON(dec *json.Decoder, depth int) (starlark.Value, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("JSON nesting exceeds %d", maxDepth)
	}
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch token := token.(type) {
	case nil:
		return starlark.None, nil
	case bool:
		return starlark.Bool(token), nil
	case string:
		return jsonString(token)
	case json.Number:
		number, err := strconv.ParseInt(string(token), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("expected a signed 64-bit JSON integer")
		}
		return starlark.MakeInt64(number), nil
	case json.Delim:
		switch token {
		case '{':
			dict := starlark.NewDict(0)
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					return nil, err
				}
				name, ok := key.(string)
				if !ok {
					return nil, fmt.Errorf("expected JSON object key")
				}
				starKey, err := jsonString(name)
				if err != nil {
					return nil, err
				}
				if _, exists, _ := dict.Get(starKey); exists {
					return nil, fmt.Errorf("duplicate JSON object key")
				}
				value, err := readJSON(dec, depth+1)
				if err != nil {
					return nil, err
				}
				if err := dict.SetKey(starKey, value); err != nil {
					return nil, err
				}
			}
			_, err := dec.Token()
			return dict, err
		case '[':
			var items []starlark.Value
			for dec.More() {
				value, err := readJSON(dec, depth+1)
				if err != nil {
					return nil, err
				}
				items = append(items, value)
			}
			_, err := dec.Token()
			return starlark.NewList(items), err
		}
	}
	return nil, fmt.Errorf("expected JSON value")
}

func jsonString(text string) (starlark.String, error) {
	if len(text) > maxText {
		return "", fmt.Errorf("text exceeds %d bytes", maxText)
	}
	return starlark.String(text), nil
}

// Walk the result while enforcing the byte budget. Rule code can share nested
// values, so expanding the whole tree into Go values before encoding is unsafe.
type output struct {
	data []byte
}

func (out *output) add(text string) error {
	if len(text) > maxOutput-len(out.data) {
		return fmt.Errorf("JSON exceeds %d bytes", maxOutput)
	}
	out.data = append(out.data, text...)
	return nil
}

func (out *output) text(text string) error {
	if !utf8.ValidString(text) {
		return fmt.Errorf("expected UTF-8 string")
	}
	if len(text)+2 > maxOutput-len(out.data) {
		return fmt.Errorf("JSON exceeds %d bytes", maxOutput)
	}
	// Marshal one bounded string, never a list, dict, or subtree.
	encoded, err := json.Marshal(text)
	if err != nil {
		return err
	}
	return out.add(string(encoded))
}

func (out *output) value(value starlark.Value, depth int) error {
	if depth > maxDepth {
		return fmt.Errorf("JSON nesting exceeds %d", maxDepth)
	}
	switch value := value.(type) {
	case starlark.NoneType:
		return out.add("null")
	case starlark.Bool:
		return out.add(strconv.FormatBool(bool(value)))
	case starlark.Int:
		number, ok := value.Int64()
		if !ok {
			return fmt.Errorf("expected a signed 64-bit integer")
		}
		return out.add(strconv.FormatInt(number, 10))
	case starlark.String:
		return out.text(string(value))
	case *starlark.List:
		if err := out.add("["); err != nil {
			return err
		}
		for i := 0; i < value.Len(); i++ {
			if i != 0 {
				if err := out.add(","); err != nil {
					return err
				}
			}
			if err := out.value(value.Index(i), depth+1); err != nil {
				return err
			}
		}
		return out.add("]")
	case *starlark.Dict:
		if err := out.add("{"); err != nil {
			return err
		}
		var key starlark.Value
		iter := value.Iterate()
		defer iter.Done()
		first := true
		for iter.Next(&key) {
			name, ok := key.(starlark.String)
			if !ok {
				return fmt.Errorf("expected string dict key, got %s", key.Type())
			}
			if !first {
				if err := out.add(","); err != nil {
					return err
				}
			}
			first = false
			if err := out.text(string(name)); err != nil {
				return err
			}
			if err := out.add(":"); err != nil {
				return err
			}
			item, _, err := value.Get(key)
			if err != nil {
				return err
			}
			if err := out.value(item, depth+1); err != nil {
				return err
			}
		}
		return out.add("}")
	default:
		return fmt.Errorf("unsupported JSON value %s", value.Type())
	}
}
