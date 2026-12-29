// Package localoracle carries one frozen resident petition to a replaced
// executable and admits at most one bounded answer frame back. The executable
// runs under execution's confined launch: an AppContainer token and a private
// Job the host read back before the guest was allowed to run. The host keeps
// every authority the resident adapter already has — offered-ID admission, the
// host-built envelope, the provider-started checkpoint and the held-uncertainty
// rule all stay exactly where they are.
//
// The frame below is a wire contract between two processes, not a world
// protocol. It carries the petition bytes and the answer; it carries no
// runtime, handle, history, environment, credential or checkpoint.
package localoracle

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	// Request: magic, a fresh host nonce, a little-endian payload length, the
	// raw SHA-256 of the payload, then the payload itself. The 60-byte header
	// leaves 65,476 payload bytes under the execution package's 65,536-byte
	// stdin bound; a larger petition is refused here rather than by widening
	// that bound.
	requestMagic       = "ORCLIPC1"
	nonceBytes         = 16
	digestBytes        = 32
	requestHeaderBytes = len(requestMagic) + nonceBytes + 4 + digestBytes
	maxRequestBytes    = 64 << 10
	maxPayloadBytes    = maxRequestBytes - requestHeaderBytes

	// Response: magic, the same nonce, the same payload digest, a little-endian
	// uint16 answer length, then 1..64 printable ASCII answer bytes. A complete
	// frame is therefore 59..122 bytes, and stdout must end with it.
	responseMagic       = "ORCLANS1"
	responseHeaderBytes = len(responseMagic) + nonceBytes + digestBytes + 2
	minAnswerBytes      = 1
	maxAnswerBytes      = 64
	minResponseBytes    = responseHeaderBytes + minAnswerBytes
	maxResponseBytes    = responseHeaderBytes + maxAnswerBytes
)

// ErrProtocol means a frame, a petition shape or an observed guest result is
// not admissible. Every wire refusal carries this class and names the field it
// refused; a refusal is never retried with a wider provider.
var ErrProtocol = errors.New("local oracle: frame is not admissible")

// Request is one parsed request frame: the nonce the host drew and the exact
// payload its digest covers. Payload is owned by the decoder.
type Request struct {
	Nonce   [nonceBytes]byte
	Payload []byte
}

// Digest answers the raw SHA-256 of this request's payload.
func (request Request) Digest() [digestBytes]byte { return sha256.Sum256(request.Payload) }

// EncodeRequest frames one request. The payload is copied into the frame and
// never retained by this package.
func EncodeRequest(nonce [nonceBytes]byte, payload []byte) ([]byte, error) {
	if len(payload) > maxPayloadBytes {
		return nil, fmt.Errorf("%w: petition is %d bytes, limit %d", ErrProtocol, len(payload), maxPayloadBytes)
	}
	frame := make([]byte, requestHeaderBytes+len(payload))
	copy(frame, requestMagic)
	copy(frame[len(requestMagic):], nonce[:])
	binary.LittleEndian.PutUint32(frame[len(requestMagic)+nonceBytes:], uint32(len(payload)))
	digest := sha256.Sum256(payload)
	copy(frame[len(requestMagic)+nonceBytes+4:], digest[:])
	copy(frame[requestHeaderBytes:], payload)
	return frame, nil
}

// DecodeRequest parses one request frame and requires it to consume the whole
// frame. The declared length is checked before any payload is copied, and the
// digest is checked before any payload is used, so a truncated, extended or
// substituted frame is refused without being interpreted.
func DecodeRequest(frame []byte) (Request, error) {
	var request Request
	if len(frame) < requestHeaderBytes {
		return request, fmt.Errorf("%w: request frame is %d bytes, header is %d", ErrProtocol, len(frame), requestHeaderBytes)
	}
	if len(frame) > maxRequestBytes {
		return request, fmt.Errorf("%w: request frame is %d bytes, limit %d", ErrProtocol, len(frame), maxRequestBytes)
	}
	if string(frame[:len(requestMagic)]) != requestMagic {
		return request, fmt.Errorf("%w: request magic is not %q", ErrProtocol, requestMagic)
	}
	copy(request.Nonce[:], frame[len(requestMagic):len(requestMagic)+nonceBytes])
	declared := binary.LittleEndian.Uint32(frame[len(requestMagic)+nonceBytes : len(requestMagic)+nonceBytes+4])
	if uint64(declared) != uint64(len(frame)-requestHeaderBytes) {
		return request, fmt.Errorf("%w: request declares %d payload bytes over %d", ErrProtocol, declared, len(frame)-requestHeaderBytes)
	}
	payload := frame[requestHeaderBytes:]
	digest := sha256.Sum256(payload)
	if !bytes.Equal(digest[:], frame[len(requestMagic)+nonceBytes+4:requestHeaderBytes]) {
		return request, fmt.Errorf("%w: request digest does not cover its payload", ErrProtocol)
	}
	request.Payload = append([]byte(nil), payload...)
	return request, nil
}

// EncodeResponse frames one answer for one request. Only printable ASCII
// answers are framed: the only admissible answers are offered choice IDs, which
// this adapter refuses to widen.
func EncodeResponse(request Request, answer []byte) ([]byte, error) {
	if len(answer) < minAnswerBytes || len(answer) > maxAnswerBytes {
		return nil, fmt.Errorf("%w: answer is %d bytes, want %d..%d", ErrProtocol, len(answer), minAnswerBytes, maxAnswerBytes)
	}
	for _, character := range answer {
		if character < 0x21 || character > 0x7e {
			return nil, fmt.Errorf("%w: answer byte 0x%02x is not printable ASCII", ErrProtocol, character)
		}
	}
	frame := make([]byte, responseHeaderBytes+len(answer))
	copy(frame, responseMagic)
	copy(frame[len(responseMagic):], request.Nonce[:])
	digest := request.Digest()
	copy(frame[len(responseMagic)+nonceBytes:], digest[:])
	binary.LittleEndian.PutUint16(frame[len(responseMagic)+nonceBytes+digestBytes:], uint16(len(answer)))
	copy(frame[responseHeaderBytes:], answer)
	return frame, nil
}

// DecodeResponse parses one response frame against the request it claims to
// answer and requires it to consume the whole captured stdout: a trailing byte,
// a second frame, another nonce, another payload's digest or a length that
// disagrees with the frame is refused. stderr is never read here.
func DecodeResponse(frame []byte, request Request) ([]byte, error) {
	if len(frame) < minResponseBytes || len(frame) > maxResponseBytes {
		return nil, fmt.Errorf("%w: response frame is %d bytes, want %d..%d", ErrProtocol, len(frame), minResponseBytes, maxResponseBytes)
	}
	if string(frame[:len(responseMagic)]) != responseMagic {
		return nil, fmt.Errorf("%w: response magic is not %q", ErrProtocol, responseMagic)
	}
	if !bytes.Equal(frame[len(responseMagic):len(responseMagic)+nonceBytes], request.Nonce[:]) {
		return nil, fmt.Errorf("%w: response does not carry this request's nonce", ErrProtocol)
	}
	digest := request.Digest()
	if !bytes.Equal(frame[len(responseMagic)+nonceBytes:len(responseMagic)+nonceBytes+digestBytes], digest[:]) {
		return nil, fmt.Errorf("%w: response does not carry this petition's digest", ErrProtocol)
	}
	declared := binary.LittleEndian.Uint16(frame[len(responseMagic)+nonceBytes+digestBytes : responseHeaderBytes])
	if int(declared) != len(frame)-responseHeaderBytes {
		return nil, fmt.Errorf("%w: response declares %d answer bytes over %d", ErrProtocol, declared, len(frame)-responseHeaderBytes)
	}
	answer := frame[responseHeaderBytes:]
	for _, character := range answer {
		if character < 0x21 || character > 0x7e {
			return nil, fmt.Errorf("%w: answer byte 0x%02x is not printable ASCII", ErrProtocol, character)
		}
	}
	return append([]byte(nil), answer...), nil
}
