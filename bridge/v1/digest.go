package bridge

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"unicode/utf8"
)

const (
	DomainRunInputs  = "origin.run.inputs/1\n"
	DomainRunDrivers = "origin.run.drivers/1\n"
	DomainRunOpen    = "origin.run.open/1\n"
	DomainEffect     = "origin.effect/1\n"
)

func DigestBytes(data []byte) Digest {
	sum := sha256.Sum256(data)
	return Digest("sha256:" + hex.EncodeToString(sum[:]))
}

// DomainDigest hashes a fixed, versioned domain prefix followed by its payload.
func DomainDigest(domain string, payload []byte) Digest {
	hash := sha256.New()
	_, _ = hash.Write([]byte(domain))
	_, _ = hash.Write(payload)
	return Digest("sha256:" + hex.EncodeToString(hash.Sum(nil)))
}

// EffectID binds the operation scope, run, attempt, and frozen request. The
// length in each frame is the number of UTF-8 bytes, encoded as uint32 BE.
func EffectID(scope, run, attempt, frozenRequestDigest string) (Digest, error) {
	if err := Digest(frozenRequestDigest).Validate(); err != nil {
		return "", err
	}
	fields := [4]string{scope, run, attempt, frozenRequestDigest}
	hash := sha256.New()
	_, _ = hash.Write([]byte(DomainEffect))
	for _, field := range fields {
		if field == "" || !utf8.ValidString(field) || uint64(len(field)) > math.MaxUint32 {
			return "", fmt.Errorf("%w: invalid effect identity field", ErrInvalidWire)
		}
		var size [4]byte
		binary.BigEndian.PutUint32(size[:], uint32(len(field)))
		_, _ = hash.Write(size[:])
		_, _ = hash.Write([]byte(field))
	}
	return Digest("sha256:" + hex.EncodeToString(hash.Sum(nil))), nil
}

func validateDigests(values ...Digest) error {
	for _, digest := range values {
		if err := digest.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func validateTokens(values ...string) error {
	for _, value := range values {
		if value == "" || !utf8.ValidString(value) {
			return fmt.Errorf("%w: expected a nonempty UTF-8 identifier", ErrInvalidWire)
		}
	}
	return nil
}

func validateCounter(value Counter) error {
	_, err := value.Uint64()
	return err
}

func validateRun(run RunRef) error {
	return validateTokens(run.WorldID, run.RunID)
}

func validateFreeze(expect FreezeExpect) error {
	return errors.Join(validateCounter(expect.Moment), validateDigests(expect.PreviousRoot, expect.Policy, expect.Generation))
}
