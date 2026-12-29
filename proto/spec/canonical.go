package spec

// This file opens the sealing rite to values that are not scripture.
//
// An aion's seal is taken over its declared scripture; authoritative state is
// sealed the same way, at every checkpoint, so that two runtimes may compare
// one number and know whether they agree about the world. Were state to be
// rendered by a second encoder, the two encoders could drift, and a replay
// would then fail — or worse, pass — for reasons that have nothing to do with
// the world. There is therefore one canonical form in this package, and this
// file is the door to it.
//
// The rules are the rules of the seal, restated here because callers outside
// this package now depend upon them: object keys ascend in byte order,
// integers are exact, non-integer and infinite numbers are refused rather
// than rounded, and no map's iteration order may be observed in the result.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// CanonicalBytes renders one value as the exact bytes its digest is taken
// over. Two values that mean the same thing render identically, whatever the
// order in which their fields or map keys were assembled.
//
// The value may be any structure the covenant's own declarations are made of:
// structs with json tags, maps with string keys, slices, strings, booleans,
// integers, whole-number JSON numerals (json.Number), json.RawMessage, and
// Measurement — an integer, the decimal position of that integer, and a unit.
// Two writings of one quantity are two records: their bytes differ. A
// floating-point value, a numeral that is not a whole number, a NaN, an
// infinity, or a map key that is not a string is refused — determinism is not
// a preference here, and a value that cannot be rendered exactly must not be
// rendered approximately. A measurement does not open that door.
func CanonicalBytes(value any) ([]byte, error) {
	reflected, err := reflectSemantic(value)
	if err != nil {
		return nil, fmt.Errorf("canonical bytes: %w", err)
	}
	return canonicalTreeBytes(reflected, true)
}

// CanonicalEqual reports whether two values render to identical CanonicalBytes.
// It renders left first and returns the first rendering error unchanged.
func CanonicalEqual(left, right any) (bool, error) {
	leftBytes, err := CanonicalBytes(left)
	if err != nil {
		return false, err
	}
	rightBytes, err := CanonicalBytes(right)
	if err != nil {
		return false, err
	}
	return bytes.Equal(leftBytes, rightBytes), nil
}

// CanonicalOwnedBytes renders a tree of owned fact values without projecting
// it again. It accepts nil, strings, booleans, int64, uint64, []any and
// map[string]any. A typed nil slice or map renders as null. The ordered
// object form returned for structs by CanonicalValue is refused, as it is by
// CanonicalBytes. Use CanonicalBytes for original, unprojected inputs.
func CanonicalOwnedBytes(value any) ([]byte, error) {
	return canonicalTreeBytes(value, false)
}

func canonicalTreeBytes(value any, allowOrderedObject bool) ([]byte, error) {
	var rendered bytes.Buffer
	if err := writeCanonicalTree(&rendered, value, allowOrderedObject); err != nil {
		return nil, fmt.Errorf("canonical bytes: %w", err)
	}
	return rendered.Bytes(), nil
}

// CanonicalDigest seals one value: the SHA-256 of its canonical bytes, in the
// prefixed lowercase hexadecimal form every hash in this covenant wears.
func CanonicalDigest(value any) (Hash, error) {
	canonical, err := CanonicalBytes(value)
	if err != nil {
		return "", err
	}
	return DigestOf(canonical), nil
}

// CanonicalValue renders one value into its canonical shape: nested maps with
// string keys, slices, and scalars, and nothing else. The result shares no
// memory with the value handed in — pointers are followed and discarded, every
// map and slice is newly made, and every leaf is a scalar copied by value.
//
// This is what the authoritative store means by owning a value. It is stricter
// than a deep copy and cheaper to trust: a value that cannot be rendered
// canonically is refused here. There is one definition of a copy in this
// covenant, and it is this one.
//
// One shape survives the copy and is then refused by the seal, and the
// asymmetry is deliberate rather than an oversight. A declared structure is
// copied into the encoder's own ordered form, which keeps the order the
// declaration wrote — and CanonicalBytes refuses that form, because re-walking
// it cannot reach the entries and would spell two different structures the
// same way. So a caller that copies a structure and then asks for its bytes is
// refused at the seal rather than at the copy. Recovery is the reason the copy
// still answers: a measurement or a quantity is recovered from that ordered
// form, and refusing it here would refuse the recovery with it.
func CanonicalValue(value any) (any, error) {
	canonical, err := reflectSemantic(value)
	if err != nil {
		return nil, fmt.Errorf("canonical value: %w", err)
	}
	return canonical, nil
}

// DigestOf seals bytes already rendered canonical. It is the one place the
// hash's written form is decided, so that no caller invents a second spelling
// of the same digest.
func DigestOf(canonical []byte) Hash {
	sum := sha256.Sum256(canonical)
	return Hash("sha256:" + hex.EncodeToString(sum[:]))
}
