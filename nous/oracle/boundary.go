package oracle

import (
	"errors"
	"fmt"
	"io"
	"math"
)

// The boundary between the world and the oracles.
//
// A petition that cannot be inscribed never reaches the wire, and a reply is
// only ever drawn from the wire up to a bound the caller chose. What lies
// beyond the bound is refused whole: no oracle returns half a revelation.

// DefaultMaxResponseBytes is how much decoded reply body an oracle may speak
// before the world stops listening: one mebibyte.
//
// This is local transport policy, not a provider maximum and not a canonical
// rule. It is the size at which an unattended caller is protected rather than
// the size any oracle is expected to need. A caller who expects longer replies
// chooses a larger finite bound explicitly through WithMaxResponseBytes.
const DefaultMaxResponseBytes int64 = 1 << 20

// maxDiagnosticBytes is how much of a failed reply is quoted back in an error.
// The quoted text is untrusted remote diagnostic text; bounding it is a size
// guarantee, not a promise that nothing sensitive was echoed by the provider.
const maxDiagnosticBytes = 4 << 10

// The refusals of the boundary. Each may be recognised with errors.Is, and
// each is wrapped in the voice of the oracle that raised it.
var (
	// ErrNoPetition is raised when Commune is given no petition at all.
	ErrNoPetition = errors.New("no petition was offered")

	// ErrTemperatureNotFinite is raised for a temperature that is NaN or
	// either infinity. Such a petition cannot be inscribed as JSON, so it is
	// refused before any request is made. Finite temperatures, including zero
	// and negatives, keep their existing meaning.
	ErrTemperatureNotFinite = errors.New("the temperature is not a finite number")

	// ErrResponseLimit is raised for a response bound that cannot be honoured:
	// zero or negative, or so large that the one byte proving the bound was
	// exceeded would overflow. It is raised by Awaken and before any request.
	ErrResponseLimit = errors.New("the response bound is not a usable size")

	// ErrResponseTooLarge is raised when a reply body exceeds its bound. No
	// revelation is returned with it, whole or partial.
	ErrResponseTooLarge = errors.New("the oracle's reply exceeded its bound")
)

// maxBytesBearer is any oracle whose reading of a reply can be bounded.
type maxBytesBearer interface {
	bindMaxResponseBytes(int64)
}

// WithMaxResponseBytes bounds how much decoded reply body an oracle will read,
// in place of DefaultMaxResponseBytes. The bound holds for every status, and a
// reply one byte past it fails with ErrResponseTooLarge rather than being
// truncated into a revelation.
//
// The bound must be positive and below math.MaxInt64; zero is refused rather
// than read as "unlimited". An unusable bound is raised by Awaken and by every
// communion, before any request is made. Like WithTimeout, the option holds
// for every oracle that honours the covenant.
func WithMaxResponseBytes[T maxBytesBearer](n int64) func(T) {
	return func(t T) { t.bindMaxResponseBytes(n) }
}

// checkResponseLimit refuses a bound that cannot be honoured.
func checkResponseLimit(n int64) error {
	switch {
	case n <= 0:
		return fmt.Errorf("%w: %d bytes; the bound must be a positive count, and zero does not mean unlimited", ErrResponseLimit, n)
	case n == math.MaxInt64:
		return fmt.Errorf("%w: %d bytes; the bound must leave room for the one byte that proves it was passed", ErrResponseLimit, n)
	}
	return nil
}

// validatePetition refuses what cannot be inscribed, before any wire is touched.
func validatePetition(p *Petition) error {
	if p == nil {
		return ErrNoPetition
	}
	if math.IsNaN(p.Temperature) || math.IsInf(p.Temperature, 0) {
		return fmt.Errorf("%w: %v", ErrTemperatureNotFinite, p.Temperature)
	}
	return nil
}

// readBounded draws at most limit+1 bytes from r and never more, so that a
// boundless oracle cannot spend the world's memory. The one extra byte is what
// distinguishes a reply of exactly limit bytes, which is accepted, from a
// longer one, which is refused.
//
// Whatever was read is returned even when the read failed, so that a failing
// status still has something to quote. The caller decides what to do with it;
// it is never handed back as a revelation.
//
// A Read may hand back bytes and an error together, so a reply can be past its
// bound and broken in the same breath. Both are then reported, and either can
// be found with errors.Is; neither refusal is allowed to hide the other. The
// extra byte is what makes a reply too large, so a reply of exactly the bound
// that fails to read is a read failure and nothing more.
func readBounded(r io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))

	oversized := int64(len(body)) > limit
	if oversized {
		body = body[:limit]
	}

	switch {
	case oversized && err != nil:
		return body, fmt.Errorf("%w of %d bytes, and what was drawn could not be read whole: %w", ErrResponseTooLarge, limit, err)
	case err != nil:
		return body, err
	case oversized:
		return body, fmt.Errorf("%w of %d bytes", ErrResponseTooLarge, limit)
	}
	return body, nil
}

// diagnostic quotes a reply back into an error, bounded and marked when cut.
func diagnostic(body []byte) string {
	if len(body) > maxDiagnosticBytes {
		return fmt.Sprintf("%s... (truncated to %d of %d retained bytes)", body[:maxDiagnosticBytes], maxDiagnosticBytes, len(body))
	}
	return string(body)
}

// silenceError names a reply that did not come back whole. The status is kept
// even when the body was oversized or could not be read at all, and the reason
// the body is incomplete is wrapped rather than discarded.
func silenceError(subject string, status int, body []byte, readErr error) error {
	if readErr != nil {
		return fmt.Errorf("%s fell silent (status %d): %s [the rest was not read: %w]", subject, status, diagnostic(body), readErr)
	}
	return fmt.Errorf("%s fell silent (status %d): %s", subject, status, diagnostic(body))
}

// revelationError names why an otherwise good reply could not be taken whole.
func revelationError(subject string, readErr error) error {
	if errors.Is(readErr, ErrResponseTooLarge) {
		return fmt.Errorf("%s spoke past its bound: %w", subject, readErr)
	}
	return fmt.Errorf("the revelation was lost in transit: %w", readErr)
}
