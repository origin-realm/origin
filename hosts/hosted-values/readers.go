package hostedvalues

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

//go:embed contracts/atoms-v1.md
var atomsContract []byte

//go:embed contracts/rgb-v1.md
var rgbContract []byte

const Book = "hosted-values-laboratory"
const AtomsKind spec.ValueKind = "balanced-atoms"
const ColorKind spec.ValueKind = "rgb8"

func Descriptor() *spec.ValuesDescriptor {
	return &spec.ValuesDescriptor{ABI: spec.ValuesABIOwnedCanonicalJSON, Readers: []spec.ValueReaderContract{
		{Kind: AtomsKind, Implementation: "laboratory.read-atoms", Version: "1.0.0", ContractDigest: spec.DigestOf(atomsContract)},
		{Kind: ColorKind, Implementation: "laboratory.read-rgb", Version: "1.0.0", ContractDigest: spec.DigestOf(rgbContract)},
	}}
}

func Readers() []genesis.HostValueReader {
	descriptor := Descriptor()
	return []genesis.HostValueReader{
		{Book: Book, Contract: descriptor.Readers[0], Read: func(raw json.RawMessage) error { _, err := ParseAtoms(raw); return err }},
		{Book: Book, Contract: descriptor.Readers[1], Read: func(raw json.RawMessage) error { _, err := ParseRGB(raw); return err }},
	}
}

type AtomCounts struct{ Left, Right map[string]uint64 }

var elementLabel = regexp.MustCompile(`^[a-z]{1,3}$`)

func ParseAtoms(raw json.RawMessage) (AtomCounts, error) {
	value, err := strictJSON(raw)
	if err != nil {
		return AtomCounts{}, err
	}
	object, ok := value.(map[string]any)
	if !ok || len(object) != 2 {
		return AtomCounts{}, errors.New("atoms requires exactly left and right")
	}
	left, err := counts(object["left"])
	if err != nil {
		return AtomCounts{}, err
	}
	right, err := counts(object["right"])
	if err != nil {
		return AtomCounts{}, err
	}
	if len(left) != len(right) {
		return AtomCounts{}, errors.New("atom labels differ")
	}
	for label, count := range left {
		other, present := right[label]
		if !present || count != other {
			return AtomCounts{}, errors.New("atom counts differ")
		}
	}
	return AtomCounts{Left: left, Right: right}, nil
}

func counts(value any) (map[string]uint64, error) {
	object, ok := value.(map[string]any)
	if !ok || len(object) == 0 {
		return nil, errors.New("atom counts requires a nonempty object")
	}
	keys := make([]string, 0, len(object))
	for label := range object {
		keys = append(keys, label)
	}
	sort.Strings(keys)
	result := make(map[string]uint64, len(object))
	var total uint64
	for _, label := range keys {
		if !elementLabel.MatchString(label) {
			return nil, errors.New("invalid element label")
		}
		number, ok := object[label].(json.Number)
		if !ok {
			return nil, errors.New("count is not an integer")
		}
		count, err := strconv.ParseUint(string(number), 10, 64)
		if err != nil || total > math.MaxUint64-count {
			return nil, errors.New("count is negative, fractional or overflowing")
		}
		total += count
		result[label] = count
	}
	return result, nil
}

func ParseRGB(raw json.RawMessage) ([3]uint8, error) {
	value, err := strictJSON(raw)
	if err != nil {
		return [3]uint8{}, err
	}
	list, ok := value.([]any)
	if !ok || len(list) != 3 {
		return [3]uint8{}, errors.New("RGB requires three samples")
	}
	var rgb [3]uint8
	for i, item := range list {
		number, ok := item.(json.Number)
		if !ok {
			return rgb, errors.New("RGB sample is not an integer")
		}
		n, err := strconv.ParseUint(string(number), 10, 8)
		if err != nil {
			return rgb, errors.New("RGB sample outside 0 through 255")
		}
		rgb[i] = uint8(n)
	}
	return rgb, nil
}

// The author reuses these parsers in its adapters and law. Duplicate refusal is
// explicit so direct author tests do not rely on the core invoking the adapter.
func strictJSON(raw json.RawMessage) (any, error) {
	if _, err := spec.CanonicalBytes(raw); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	value, err := jsonValue(decoder)
	if err != nil {
		return nil, err
	}
	if _, err = decoder.Token(); err != io.EOF {
		return nil, errors.New("trailing JSON")
	}
	return value, nil
}

func jsonValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	delimiter, compound := token.(json.Delim)
	if !compound {
		return token, nil
	}
	switch delimiter {
	case '{':
		object := make(map[string]any)
		for decoder.More() {
			token, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			key, ok := token.(string)
			if !ok {
				return nil, errors.New("object key is not text")
			}
			if _, duplicate := object[key]; duplicate {
				return nil, fmt.Errorf("duplicate member %q", key)
			}
			value, err := jsonValue(decoder)
			if err != nil {
				return nil, err
			}
			object[key] = value
		}
		_, err = decoder.Token()
		return object, err
	case '[':
		list := make([]any, 0)
		for decoder.More() {
			value, err := jsonValue(decoder)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		_, err = decoder.Token()
		return list, err
	}
	return nil, errors.New("unexpected JSON delimiter")
}
