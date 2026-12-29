// Package scaleprofile is a bounded author-owned quantitative sampling world.
package scaleprofile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"

	"github.com/origin-realm/origin/proto/spec"
)

const ParameterBits = 256
const MaxCells = 4096
const MaxDetailBytes = 32768
const maxProfileBytes = 4096

// Quantity is immutable-by-value wire data. No big.Int or caller-owned buffer
// is retained. SI conversion happens before sealing, never inside a reader.
type Quantity struct {
	Dimension   string `json:"dimension"`
	Reference   string `json:"reference"`
	Numerator   string `json:"numerator"`
	Denominator string `json:"denominator"`
}

type Profile struct {
	Extent     Quantity `json:"extent"`
	SpaceStep  Quantity `json:"space_step"`
	Span       Quantity `json:"span"`
	TimeStep   Quantity `json:"time_step"`
	ByteBudget uint64   `json:"byte_budget"`
}

var positiveText = regexp.MustCompile(`^[1-9][0-9]{0,77}$`)
var localReference = regexp.MustCompile(`^world:[A-Za-z0-9][A-Za-z0-9._/-]{0,79}$`)

func natural(text string) (*big.Int, error) {
	if !positiveText.MatchString(text) {
		return nil, errors.New("positive canonical integer text required")
	}
	n, ok := new(big.Int).SetString(text, 10)
	if !ok || n.BitLen() > ParameterBits {
		return nil, errors.New("quantity parameter exceeds 256 bits")
	}
	return n, nil
}

func (q Quantity) rational() (*big.Rat, error) {
	if !((q.Dimension == "space" && q.Reference == "m") || (q.Dimension == "time" && q.Reference == "s") ||
		((q.Dimension == "space" || q.Dimension == "time") && localReference.MatchString(q.Reference))) {
		return nil, errors.New("unknown dimension or reference")
	}
	n, err := natural(q.Numerator)
	if err != nil {
		return nil, err
	}
	d, err := natural(q.Denominator)
	if err != nil {
		return nil, err
	}
	if new(big.Int).GCD(nil, nil, n, d).Cmp(big.NewInt(1)) != 0 {
		return nil, errors.New("wire quantity must already be reduced")
	}
	return new(big.Rat).SetFrac(n, d), nil
}

// SI supports only m, km, mm, s and ms. Inputs are bounded positive decimal
// integers; reduction and prefix conversion are exact and precede admission.
func SI(numerator, denominator, unit string) (Quantity, error) {
	n, err := natural(numerator)
	if err != nil {
		return Quantity{}, err
	}
	d, err := natural(denominator)
	if err != nil {
		return Quantity{}, err
	}
	q := Quantity{}
	switch unit {
	case "m", "km", "mm":
		q.Dimension, q.Reference = "space", "m"
	case "s", "ms":
		q.Dimension, q.Reference = "time", "s"
	default:
		return q, errors.New("unsupported SI unit")
	}
	if unit == "km" {
		n.Mul(n, big.NewInt(1000))
	}
	if unit == "mm" || unit == "ms" {
		d.Mul(d, big.NewInt(1000))
	}
	r := new(big.Rat).SetFrac(n, d)
	q.Numerator, q.Denominator = r.Num().String(), r.Denom().String()
	_, err = q.rational()
	return q, err
}

// ResolutionOrder compares steps, not cell count, cost, or causal tiers.
// Extent/span must describe the same domain for a profile comparison.
func ResolutionOrder(a, b Profile) (string, error) {
	for _, p := range []Profile{a, b} {
		if _, err := dimensions(p); err != nil {
			return "", err
		}
	}
	if a.SpaceStep.Reference != b.SpaceStep.Reference || a.TimeStep.Reference != b.TimeStep.Reference {
		return "incomparable-reference", nil
	}
	if a.Extent != b.Extent || a.Span != b.Span {
		return "incomparable-domain", nil
	}
	x, _ := a.SpaceStep.rational()
	y, _ := b.SpaceStep.rational()
	s := x.Cmp(y)
	x, _ = a.TimeStep.rational()
	y, _ = b.TimeStep.rational()
	t := x.Cmp(y)
	if s*t < 0 {
		return "incomparable-tradeoff", nil
	}
	if s == 0 && t == 0 {
		return "equal", nil
	}
	if s <= 0 && t <= 0 {
		return "finer", nil
	}
	return "coarser", nil
}

type shape struct{ Space, Time, Count int64 }

func dimensions(p Profile) (shape, error) {
	var result shape
	counts := []*int64{&result.Space, &result.Time}
	for i, pair := range [][2]Quantity{{p.Extent, p.SpaceStep}, {p.Span, p.TimeStep}} {
		dimension := []string{"space", "time"}[i]
		if pair[0].Dimension != dimension || pair[1].Dimension != dimension || pair[0].Reference != pair[1].Reference {
			return result, errors.New("sampling dimension/reference mismatch")
		}
		a, err := pair[0].rational()
		if err != nil {
			return result, err
		}
		b, err := pair[1].rational()
		if err != nil {
			return result, err
		}
		ratio := new(big.Rat).Quo(a, b)
		n, rem := new(big.Int), new(big.Int)
		n.QuoRem(ratio.Num(), ratio.Denom(), rem)
		if rem.Sign() != 0 {
			n.Add(n, big.NewInt(1))
		}
		if !n.IsInt64() || n.Sign() <= 0 || n.Cmp(big.NewInt(MaxCells)) > 0 {
			return result, errors.New("sample axis exceeds finite example cap")
		}
		*counts[i] = n.Int64()
	}
	// Divide before multiplying: conversions and product are bounded before
	// any cell allocation. The cap also fits summary/law int64 and Go int.
	if result.Space > MaxCells/result.Time {
		return result, errors.New("sample product exceeds finite example cap")
	}
	result.Count = result.Space * result.Time
	if p.ByteBudget == 0 || p.ByteBudget > MaxDetailBytes {
		return result, errors.New("invalid canonical-detail-byte budget")
	}
	return result, nil
}

func wire(v any) (json.RawMessage, error) { b, err := json.Marshal(v); return b, err }

func strict(raw json.RawMessage, target any, limit int) error {
	if len(raw) == 0 || len(raw) > limit {
		return errors.New("value exceeds bounded wire size")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := uniqueJSON(d, 0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("trailing JSON")
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return err
	}
	_, err := spec.CanonicalBytes(raw)
	return err
}

// encoding/json matches struct tags without regard to case. The wire
// contract does not: inspect exact decoded member names after strict has
// bounded the input and rejected duplicate names (including escaped ones).
func exactObject(raw json.RawMessage, keys ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if len(fields) != len(keys) {
		return nil, errors.New("object must contain exactly the contract members")
	}
	for _, key := range keys {
		if _, ok := fields[key]; !ok {
			return nil, fmt.Errorf("missing exact member %q", key)
		}
	}
	return fields, nil
}

func uniqueJSON(d *json.Decoder, depth int) error {
	if depth > 8 {
		return errors.New("value nesting exceeds profile contract")
	}
	t, err := d.Token()
	if err != nil {
		return err
	}
	delim, compound := t.(json.Delim)
	if !compound {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return err
			}
			key, ok := k.(string)
			if !ok || seen[key] {
				return fmt.Errorf("duplicate/invalid member %v", k)
			}
			seen[key] = true
			if err := uniqueJSON(d, depth+1); err != nil {
				return err
			}
		}
	case '[':
		for d.More() {
			if err := uniqueJSON(d, depth+1); err != nil {
				return err
			}
		}
	default:
		return errors.New("unexpected delimiter")
	}
	_, err = d.Token()
	return err
}

func ParseProfile(raw json.RawMessage) (Profile, error) {
	var p Profile
	if err := strict(raw, &p, maxProfileBytes); err != nil {
		return p, err
	}
	fields, err := exactObject(raw, "extent", "space_step", "span", "time_step", "byte_budget")
	if err != nil {
		return p, err
	}
	for _, key := range []string{"extent", "space_step", "span", "time_step"} {
		if _, err := exactObject(fields[key], "dimension", "reference", "numerator", "denominator"); err != nil {
			return p, fmt.Errorf("%s: %w", key, err)
		}
	}
	_, err = prepare(p)
	return p, err
}
