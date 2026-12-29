package localoracle

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync/atomic"

	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident"
)

// SelectPolicy chooses exactly one ID offered in a resident selection. The
// policy may inspect the document and should honor ctx. It cannot change the
// host's offered IDs by mutating its copy of the document.
type SelectPolicy func(ctx context.Context, document resident.PolicyDocument) (string, error)

// SelectionOracle adapts a trusted Go policy in the host process. It performs
// no process launch or isolation and produces no localoracle process receipt.
// If callers commune concurrently, the policy must be safe to call concurrently.
type SelectionOracle struct {
	choose SelectPolicy
	silent atomic.Bool
}

var _ oracle.Oracle = (*SelectionOracle)(nil)

// NewSelectionOracle constructs a ready-to-use device without calling choose.
// A nil policy is refused before communion.
func NewSelectionOracle(choose SelectPolicy) *SelectionOracle {
	return &SelectionOracle{choose: choose}
}

func (*SelectionOracle) Name() string { return "compiled-resident-selection" }

// Awaken restores service after Silence. It does not invoke the policy.
func (device *SelectionOracle) Awaken(ctx context.Context) error {
	if err := checkPolicy(ctx, device.choose); err != nil {
		return err
	}
	device.silent.Store(false)
	return nil
}

// Silence refuses new calls until Awaken. It does not cancel an in-flight
// callback; the caller owns that callback's context.
func (device *SelectionOracle) Silence(ctx context.Context) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	device.silent.Store(true)
	return nil
}

// Commune runs the policy once on the adapter's selection document.
func (device *SelectionOracle) Commune(ctx context.Context, petition *oracle.Petition) (*oracle.Revelation, error) {
	if err := checkPolicy(ctx, device.choose); err != nil {
		return nil, err
	}
	if device.silent.Load() {
		return nil, ErrSilent
	}
	answer, err := chooseOffered(ctx, petition, device.choose)
	if err != nil {
		return nil, err
	}
	return &oracle.Revelation{Content: answer}, nil
}

// CommuneStream carries the synchronous outcome in one buffered fragment.
func (device *SelectionOracle) CommuneStream(ctx context.Context, petition *oracle.Petition) (<-chan oracle.Fragment, error) {
	return resident.StreamPolicyReply(device.Commune(ctx, petition))
}

// ReplySelectionFrame accepts one complete localoracle request frame and
// returns one response for the same nonce and payload. It does not read pipes,
// attest to the peer or guest identity, launch a process, or create a receipt.
func ReplySelectionFrame(ctx context.Context, frame []byte, choose SelectPolicy) ([]byte, error) {
	if err := checkPolicy(ctx, choose); err != nil {
		return nil, err
	}
	request, err := DecodeRequest(frame)
	if err != nil {
		return nil, err
	}
	var petition oracle.Petition
	if err := json.Unmarshal(request.Payload, &petition); err != nil {
		return nil, fmt.Errorf("%w: decode petition: %w", ErrProtocol, err)
	}
	rendered, err := renderPayload(&petition)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(rendered, request.Payload) {
		return nil, fmt.Errorf("%w: payload is not a host-rendered petition", ErrProtocol)
	}
	answer, err := chooseOffered(ctx, &petition, choose)
	if err != nil {
		return nil, err
	}
	return EncodeResponse(request, []byte(answer))
}

// ServeSelectionOnce reads one request through EOF (or one byte over the
// request bound) and writes one complete response. It does not begin I/O with
// a cancelled context, but cannot interrupt an already blocked Read or Write.
// Cancellation after a complete write is reported without retracting the bytes.
func ServeSelectionOnce(ctx context.Context, input io.Reader, output io.Writer, choose SelectPolicy) error {
	if err := checkPolicy(ctx, choose); err != nil {
		return err
	}
	if input == nil || output == nil {
		return fmt.Errorf("%w: missing guest input or output", ErrInvalidConfig)
	}
	frame, err := io.ReadAll(io.LimitReader(input, maxRequestBytes+1))
	if err != nil {
		return err
	}
	response, err := ReplySelectionFrame(ctx, frame, choose)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	n, err := output.Write(response)
	if err != nil {
		return err
	}
	if n != len(response) {
		return io.ErrShortWrite
	}
	return ctx.Err()
}

func chooseOffered(ctx context.Context, petition *oracle.Petition, choose SelectPolicy) (string, error) {
	document, err := resident.ParsePolicyDocument(petition)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrProtocol, err)
	}
	// Save IDs, not the slice passed to policy code.
	offered := make(map[string]struct{}, len(document.Choices))
	for _, choice := range document.Choices {
		offered[choice.ID] = struct{}{}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	answer, err := choose(ctx, document)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", ctxErr
	}
	if err != nil {
		return "", err
	}
	if _, valid := offered[answer]; !valid {
		return "", fmt.Errorf("%w: %w: %w", oracle.ErrCompletionRefused, ErrProtocol, resident.ErrInvalidAnswer)
	}
	return answer, nil
}

func checkContext(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("%w: nil context", ErrInvalidConfig)
	}
	return ctx.Err()
}

func checkPolicy(ctx context.Context, choose SelectPolicy) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if choose == nil {
		return fmt.Errorf("%w: nil selection policy", ErrInvalidConfig)
	}
	return nil
}
