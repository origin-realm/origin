// Package contract defines the offline wire contracts for the 0x00 lab.
package contract

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	LedgerVersion  = "origin.lab00/ledger/v1"
	BackendVersion = "origin.lab00/backend/v1"
)

// Digest is written as sha256: followed by 64 lowercase hex digits.
type Digest string

// DigestBytes seals the exact, unmodified bytes of an artifact.
func DigestBytes(body []byte) Digest {
	sum := sha256.Sum256(body)
	return Digest("sha256:" + hex.EncodeToString(sum[:]))
}

func (d Digest) validate() error {
	if !digestSyntax.MatchString(string(d)) {
		return errors.New("expected lowercase sha256 digest")
	}
	return nil
}

// ArtifactRef names retained bytes relative to the caller's artifact root.
// The reference has no filesystem authority of its own.
type ArtifactRef struct {
	Digest  Digest `json:"digest"`
	Locator string `json:"locator"`
	Bytes   uint64 `json:"bytes"`
}

func (ref ArtifactRef) Validate() error {
	if err := ref.Digest.validate(); err != nil {
		return err
	}
	if len(ref.Locator) > 512 {
		return errors.New("artifact locator is too long")
	}
	for _, segment := range strings.Split(ref.Locator, "/") {
		if !identifier.MatchString(segment) || strings.HasSuffix(segment, ".") {
			return errors.New("artifact locator requires relative slash-separated identifiers")
		}
	}
	return nil
}

var (
	digestSyntax = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	identifier   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	modelID      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,159}$`)
)

func canonicalDecode[T any](body []byte) (T, error) {
	var value T
	if !utf8.Valid(body) || len(body) == 0 || body[0] != '{' {
		return value, errors.New("expected a UTF-8 JSON object")
	}
	if err := json.Unmarshal(body, &value); err != nil {
		return value, fmt.Errorf("decode JSON: %w", err)
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return value, err
	}
	if !bytes.Equal(body, canonical) {
		return value, errors.New("JSON does not match canonical field order, values, and spelling")
	}
	return value, nil
}

func domainDigest(domain string, body []byte) Digest {
	input := make([]byte, 0, len(domain)+1+len(body))
	input = append(input, domain...)
	input = append(input, 0)
	input = append(input, body...)
	return DigestBytes(input)
}

func validateArtifacts(refs ...ArtifactRef) error {
	for i, ref := range refs {
		if err := ref.Validate(); err != nil {
			return fmt.Errorf("artifact %d: %w", i+1, err)
		}
	}
	return nil
}

func validateReferences(refs []Digest) error {
	if len(refs) == 0 {
		return errors.New("reference array must be nonempty")
	}
	seen := make(map[Digest]struct{}, len(refs))
	for _, ref := range refs {
		if err := ref.validate(); err != nil {
			return err
		}
		if _, duplicate := seen[ref]; duplicate {
			return errors.New("reference array contains a duplicate digest")
		}
		seen[ref] = struct{}{}
	}
	return nil
}
