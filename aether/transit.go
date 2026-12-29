package aether

// This file is the river between aions. A sealed envelope from an exited
// run crosses it toward a destination's admission edict; the decision the
// boundary carved crosses back. Nothing crosses in the other direction —
// the source body and the raw ledger stay where they were carved.

import (
	"strings"
	"sync"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// Transit is the in-process passage between aions.
type Transit struct {
	seal sync.Mutex
}

// NewTransit opens a passage.
func NewTransit() *Transit {
	return &Transit{}
}

// Carry presents one sealed envelope before the destination's admission
// edict. The request identity is the envelope's own seal, so carrying the
// same envelope twice asks one question, and the destination answers once.
func (t *Transit) Carry(destination *kernel.Runtime, ark spec.Ark) (spec.AdmissionDecision, error) {
	t.seal.Lock()
	defer t.seal.Unlock()
	// The bare digest hex: the prefixed form names a hash, not an identity,
	// and the destination derives incarnation, body, and lease names from
	// the request identity — a colon or a dot there would break the
	// address grammar those names must speak.
	requestID := "transit-" + strings.TrimPrefix(string(ark.EnvelopeHash), "sha256:")
	decision, _, err := SubmitAdmission(destination, requestID, ark)
	return decision, err
}
