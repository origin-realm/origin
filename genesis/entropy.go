package genesis

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/proto/spec"
)

const (
	entropyAlgorithm    = "sha256-counter-v1"
	entropyDistribution = "uniform-inclusive-int64-v1"
)

// EntropyArbitration carries every authoritative position into one stateless
// draw. The caller owns the cursor, and the draw is a deterministic
// derivation from the supplied fields.
type EntropyArbitration struct {
	SeedCommitment spec.Hash
	RunID          spec.RunID
	Stream         spec.EntropyStreamDeclaration
	PrayerID       spec.PrayerID
	CausalParents  []spec.EventID
	StreamIndex    uint64
	Consumer       spec.EventID
}

// ArbitrateEntropy returns a complete draw audit that is not yet bound
// to an event. The caller inscribes it as an entropy.drawn audit event,
// which CHRONOS places and the consuming deed references.
func ArbitrateEntropy(arbitration EntropyArbitration) (spec.Lot, error) {
	seedHex, parents, err := validateEntropyArbitration(arbitration)
	if err != nil {
		return spec.Lot{}, err
	}

	candidate := func(rejectionIndex uint64) ([sha256.Size]byte, error) {
		input, err := spec.EncodeFields(
			seedHex,
			string(arbitration.PrayerID),
			arbitration.Stream.Domain,
			string(arbitration.Stream.StreamID),
			strconv.FormatUint(arbitration.StreamIndex, 10),
			arbitration.Stream.Algorithm,
			parents,
			strconv.FormatUint(rejectionIndex, 10),
		)
		if err != nil {
			return [sha256.Size]byte{}, fmt.Errorf("genesis: entropy candidate: %w", err)
		}
		return sha256.Sum256(input), nil
	}

	return arbitrateEntropyWithCandidate(arbitration, parents, candidate)
}

type entropyCandidate func(rejectionIndex uint64) ([sha256.Size]byte, error)

func arbitrateEntropyWithCandidate(
	arbitration EntropyArbitration,
	parents string,
	candidate entropyCandidate,
) (spec.Lot, error) {
	if candidate == nil {
		return spec.Lot{}, errors.New("genesis: entropy refuses a missing candidate derivation")
	}

	requestID, err := entropyRequestID(arbitration)
	if err != nil {
		return spec.Lot{}, err
	}
	parentSetHash := entropyHash([]byte(parents))

	for rejected := uint64(0); ; {
		digest, err := candidate(rejected)
		if err != nil {
			return spec.Lot{}, fmt.Errorf("genesis: entropy refuses candidate %d: %w", rejected, err)
		}
		result, accepted := uniformInclusiveInt64(digest, arbitration.Stream.Minimum, arbitration.Stream.Maximum)
		if accepted {
			commitment, err := entropyDerivationCommitment(digest, rejected, result)
			if err != nil {
				return spec.Lot{}, err
			}
			lot := spec.Lot{
				Request: spec.Draw{
					RequestID:      requestID,
					RunID:          arbitration.RunID,
					CausalIntentID: arbitration.PrayerID,
					StreamID:       arbitration.Stream.StreamID,
					Domain:         arbitration.Stream.Domain,
					StreamIndex:    arbitration.StreamIndex,
					Algorithm:      arbitration.Stream.Algorithm,
					Distribution:   arbitration.Stream.Distribution,
					Minimum:        arbitration.Stream.Minimum,
					Maximum:        arbitration.Stream.Maximum,
					ParentSetHash:  parentSetHash,
				},
				RawDigest:            entropyDigestHash(digest),
				RejectionCount:       rejected,
				Result:               result,
				DerivationCommitment: commitment,
			}
			if err := lot.Sanctify(); err != nil {
				return spec.Lot{}, fmt.Errorf("genesis: entropy refuses its derived lot: %w", err)
			}
			return lot, nil
		}
		next, err := nextRejectionCount(rejected)
		if err != nil {
			return spec.Lot{}, err
		}
		rejected = next
	}
}

func validateEntropyArbitration(arbitration EntropyArbitration) (string, string, error) {
	seedHex, err := entropyDigestText(arbitration.SeedCommitment)
	if err != nil {
		return "", "", err
	}
	if arbitration.RunID == "" {
		return "", "", errors.New("genesis: entropy refuses an empty run ID")
	}
	if arbitration.Stream.StreamID == "" {
		return "", "", errors.New("genesis: entropy refuses an empty stream ID")
	}
	if arbitration.PrayerID == "" {
		return "", "", errors.New("genesis: entropy refuses an empty prayer ID")
	}
	if arbitration.Consumer == "" {
		return "", "", errors.New("genesis: entropy refuses an empty consumer")
	}
	if arbitration.Stream.Domain == "" {
		return "", "", errors.New("genesis: entropy refuses an empty domain")
	}
	if arbitration.Stream.Algorithm != entropyAlgorithm {
		return "", "", fmt.Errorf("genesis: entropy refuses algorithm %q", arbitration.Stream.Algorithm)
	}
	if arbitration.Stream.Distribution != entropyDistribution {
		return "", "", fmt.Errorf("genesis: entropy refuses distribution %q", arbitration.Stream.Distribution)
	}
	if arbitration.Stream.Budget == 0 {
		return "", "", errors.New("genesis: entropy refuses a zero stream budget")
	}
	if arbitration.StreamIndex == 0 || arbitration.StreamIndex > arbitration.Stream.Budget {
		return "", "", fmt.Errorf(
			"genesis: entropy refuses stream index %d outside declared budget 1..%d",
			arbitration.StreamIndex,
			arbitration.Stream.Budget,
		)
	}
	if arbitration.Stream.Minimum > arbitration.Stream.Maximum {
		return "", "", fmt.Errorf(
			"genesis: entropy refuses inverted range %d..%d",
			arbitration.Stream.Minimum,
			arbitration.Stream.Maximum,
		)
	}

	textFields := []string{
		string(arbitration.RunID),
		string(arbitration.Stream.StreamID),
		string(arbitration.PrayerID),
		arbitration.Stream.Domain,
		arbitration.Stream.Algorithm,
		arbitration.Stream.Distribution,
		string(arbitration.Consumer),
	}
	for index, field := range textFields {
		if !utf8.ValidString(field) {
			return "", "", fmt.Errorf("genesis: entropy refuses non-UTF-8 identity field %d", index)
		}
	}

	for index, parent := range arbitration.CausalParents {
		if parent == "" {
			return "", "", fmt.Errorf("genesis: entropy refuses empty causal parent %d", index)
		}
		if !utf8.ValidString(string(parent)) {
			return "", "", fmt.Errorf("genesis: entropy refuses non-UTF-8 causal parent %d", index)
		}
		if index > 0 && arbitration.CausalParents[index-1] >= parent {
			return "", "", errors.New("genesis: entropy refuses causal parents that are not strictly sorted")
		}
	}
	return seedHex, joinEntropyParents(arbitration.CausalParents), nil
}

// The request identity hashes four length-prefixed fields. Global draw
// order is deliberately absent because it is authoritative runtime state.
func entropyRequestID(arbitration EntropyArbitration) (string, error) {
	input, err := spec.EncodeFields(
		string(arbitration.RunID),
		string(arbitration.Stream.StreamID),
		strconv.FormatUint(arbitration.StreamIndex, 10),
		string(arbitration.PrayerID),
	)
	if err != nil {
		return "", fmt.Errorf("genesis: entropy request identity: %w", err)
	}
	sum := sha256.Sum256(input)
	return hex.EncodeToString(sum[:]), nil
}

// The commitment binds the accepted digest, rejected-candidate count,
// and mapped result using the same length-prefixed UTF-8 field encoding.
func entropyDerivationCommitment(digest [sha256.Size]byte, rejected uint64, result int64) (spec.Hash, error) {
	// The covenant owns the commitment formula; the arbiter borrows it so a
	// second encoding can never drift from the pinned one.
	return spec.LotDerivationCommitment(
		spec.Hash("sha256:"+hex.EncodeToString(digest[:])), rejected, result,
	)
}

func uniformInclusiveInt64(digest [sha256.Size]byte, minimum, maximum int64) (int64, bool) {
	if minimum > maximum {
		return 0, false
	}
	min := big.NewInt(minimum)
	span := new(big.Int).Sub(big.NewInt(maximum), min)
	span.Add(span, big.NewInt(1))

	space := new(big.Int).Lsh(big.NewInt(1), sha256.Size*8)
	limit := new(big.Int).Quo(space, span)
	limit.Mul(limit, span)
	candidate := new(big.Int).SetBytes(digest[:])
	if candidate.Cmp(limit) >= 0 {
		return 0, false
	}

	mapped := new(big.Int).Mod(candidate, span)
	mapped.Add(mapped, min)
	return mapped.Int64(), true
}

func nextRejectionCount(rejected uint64) (uint64, error) {
	if rejected == math.MaxUint64 {
		return 0, errors.New("genesis: entropy refuses rejection-count overflow")
	}
	return rejected + 1, nil
}

func entropyDigestText(value spec.Hash) (string, error) {
	text, ok := strings.CutPrefix(string(value), "sha256:")
	if !ok || len(text) != sha256.Size*2 {
		return "", errors.New("genesis: entropy refuses a malformed seed commitment")
	}
	decoded, err := hex.DecodeString(text)
	if err != nil || len(decoded) != sha256.Size || text != strings.ToLower(text) {
		return "", errors.New("genesis: entropy refuses a malformed seed commitment")
	}
	return text, nil
}

func joinEntropyParents(parents []spec.EventID) string {
	text := make([]string, len(parents))
	for index, parent := range parents {
		text[index] = string(parent)
	}
	return strings.Join(text, ",")
}

func entropyDigestHash(digest [sha256.Size]byte) spec.Hash {
	return spec.Hash("sha256:" + hex.EncodeToString(digest[:]))
}

func entropyHash(value []byte) spec.Hash {
	digest := sha256.Sum256(value)
	return entropyDigestHash(digest)
}
