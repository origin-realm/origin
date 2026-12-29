package resident

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh/resident/countercheck"
)

const (
	packedCertificateVersion = countercheck.PackedVersion
	// PackedOriginalLimit bounds the uncompressed certificate.
	PackedOriginalLimit = 256 << 10
	packedStreamLimit   = 64 << 10
	// PackedEnvelopeLimit bounds the UTF-8 JSON transport.
	PackedEnvelopeLimit    = 96 << 10
	packedCertificateDepth = 17 // Include the root, which the proof reader counts as depth zero.
)

var (
	// ErrPackedUnfinished identifies an otherwise unsupported transport size.
	ErrPackedUnfinished = countercheck.ErrPackedUnfinished
	// ErrPackedRejected identifies damaged or unsupported transport and syntax.
	ErrPackedRejected = countercheck.ErrPackedRejected
)

type packedCertificate struct {
	Version string `json:"version"`
	Bytes   int    `json:"bytes"`
	SHA256  string `json:"sha256"`
	Zlib    string `json:"zlib"`
}

// PackCertificate wraps the original bytes without checking or rewriting the
// mathematical proof. Both copies pass the same existing credential check.
func PackCertificate(original []byte) ([]byte, error) {
	if err := validatePackedOriginal(original); err != nil {
		return nil, err
	}
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	if _, err := writer.Write(original); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	if compressed.Len() > packedStreamLimit {
		return nil, packedLimit("compressed stream")
	}
	sum := sha256.Sum256(original)
	envelope, err := json.Marshal(packedCertificate{
		Version: packedCertificateVersion,
		Bytes:   len(original),
		SHA256:  hex.EncodeToString(sum[:]),
		Zlib:    base64.StdEncoding.EncodeToString(compressed.Bytes()),
	})
	if err != nil {
		return nil, err
	}
	if len(envelope) > PackedEnvelopeLimit {
		return nil, packedLimit("outer envelope")
	}
	if err := guardPackedBytes(envelope); err != nil {
		return nil, err
	}
	return envelope, nil
}

// UnpackCertificate returns the exact bounded original bytes, not a verdict.
// Any canonical zlib stream that decodes to those bytes is allowed.
func UnpackCertificate(body []byte) ([]byte, error) {
	if len(body) > PackedEnvelopeLimit {
		return nil, packedLimit("outer envelope")
	}
	if err := guardPackedBytes(body); err != nil {
		return nil, err
	}
	// All four member names and their values are ASCII and have no escape
	// sequences. Reject alternate spellings without changing the bytes.
	if !utf8.Valid(body) || bytes.ContainsRune(body, '\\') {
		return nil, packedReject("outer envelope encoding")
	}
	fields := packedObject(body, "version", "bytes", "sha256", "zlib")
	if len(fields) != 4 || string(fields["version"]) != strconv.Quote(packedCertificateVersion) {
		return nil, packedReject("outer envelope fields or version")
	}
	size, err := packedOriginalSize(fields["bytes"])
	if err != nil {
		return nil, err
	}
	hash, stream := packedString(fields["sha256"]), packedString(fields["zlib"])
	var want [sha256.Size]byte
	if len(hash) != hex.EncodedLen(len(want)) || strings.ToLower(hash) != hash {
		return nil, packedReject("original certificate digest")
	}
	if _, err := hex.Decode(want[:], []byte(hash)); err != nil {
		return nil, packedReject("original certificate digest")
	}
	if len(stream) > base64.StdEncoding.EncodedLen(packedStreamLimit) {
		return nil, packedLimit("compressed stream")
	}
	if strings.ContainsAny(stream, "\r\n") {
		return nil, packedReject("Base64 encoding")
	}
	compressed, err := base64.StdEncoding.Strict().DecodeString(stream)
	if err != nil {
		return nil, packedReject("Base64 encoding")
	}
	// EncodedLen rounds up; the decoded value may be one or two bytes over
	// the actual cap even when the text fits.
	if len(compressed) > packedStreamLimit {
		return nil, packedLimit("compressed stream")
	}
	original, err := inflatePackedOriginal(compressed, size)
	if err != nil {
		return nil, err
	}
	if sha256.Sum256(original) != want {
		return nil, packedReject("original certificate digest mismatch")
	}
	if err := validatePackedOriginal(original); err != nil {
		return nil, err
	}
	return original, nil
}

func inflatePackedOriginal(compressed []byte, size int) ([]byte, error) {
	if len(compressed) < 2 || compressed[1]&0x20 != 0 {
		return nil, packedReject("zlib header or preset dictionary")
	}
	// bytes.Reader implements io.ByteReader: zlib must not buffer unread
	// bytes past the checksum. That lets us reject a trailer or a second stream.
	source := bytes.NewReader(compressed)
	reader, err := zlib.NewReader(source)
	if err != nil {
		return nil, packedReject("zlib stream")
	}
	raw, readErr := io.ReadAll(io.LimitReader(reader, int64(size)+1))
	closeErr := reader.Close()
	if len(raw) > PackedOriginalLimit {
		return nil, packedLimit("original certificate")
	}
	// When len(raw)==size the +1 reader leaves space to reach real EOF and
	// make zlib verify Adler-32. Hitting the artificial EOF cannot match size.
	if readErr != nil || closeErr != nil || len(raw) != size || source.Len() != 0 {
		return nil, packedReject("zlib checksum, length, or trailer")
	}
	return raw, nil
}

func packedOriginalSize(raw []byte) (int, error) {
	if len(raw) == 0 || raw[0] < '1' || raw[0] > '9' {
		return 0, packedReject("original certificate length")
	}
	for _, c := range raw[1:] {
		if c < '0' || c > '9' {
			return 0, packedReject("original certificate length")
		}
	}
	size, err := strconv.ParseUint(string(raw), 10, 64)
	if err != nil || size > PackedOriginalLimit {
		return 0, packedLimit("original certificate")
	}
	return int(size), nil
}

func guardPackedBytes(raw []byte) error {
	if seatbudget.ContainsCredential(string(raw), "") {
		return errMaterialCredential
	}
	return nil
}

func validatePackedOriginal(raw []byte) error {
	if len(raw) > PackedOriginalLimit {
		return packedLimit("original certificate")
	}
	if err := guardPackedBytes(raw); err != nil {
		return err
	}
	if !utf8.Valid(raw) {
		return packedReject("original certificate encoding")
	}
	if !packedDepthWithinLimit(raw) {
		return packedLimit("original certificate nesting depth")
	}
	fields := packedObject(raw, "machine", "macros", "shapes", "entry", "families")
	var machine string
	if json.Unmarshal(fields["machine"], &machine) != nil || strings.TrimSpace(machine) == "" ||
		!packedArray(fields["macros"]) || !packedArray(fields["shapes"]) ||
		len(bytes.TrimSpace(fields["shapes"][1:len(fields["shapes"])-1])) != 0 {
		return packedReject("original certificate top level")
	}
	if families, present := fields["families"]; present && !packedArray(families) {
		return packedReject("original certificate family")
	}
	entry := packedObject(fields["entry"], "steps", "target")
	var target string
	if !packedArray(entry["steps"]) || json.Unmarshal(entry["target"], &target) != nil || target != "halt" {
		return packedReject("the original certificate is not a standalone halting proof")
	}
	// This is a shape check, not validation of the machine or any proof step.
	return nil
}

func packedArray(field []byte) bool { return len(field) >= 2 && field[0] == '[' }

func packedString(raw []byte) string {
	if len(raw) >= 2 && raw[0] == '"' {
		return string(raw[1 : len(raw)-1])
	}
	return ""
}

// packedDepthWithinLimit is just a structural depth pass; the standard JSON
// decoder below is responsible for all syntax checks.
func packedDepthWithinLimit(raw []byte) bool {
	depth, quoted := 0, false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if quoted {
			switch c {
			case '\\':
				i++
			case '"':
				quoted = false
			}
			continue
		}
		switch c {
		case '"':
			quoted = true
		case '{', '[':
			depth++
			if depth > packedCertificateDepth {
				return false
			}
		case '}', ']':
			depth--
		}
	}
	return true
}

func packedObject(raw []byte, names ...string) map[string]json.RawMessage {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage, len(names))
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] != nil {
			return nil
		}
		if !slices.Contains(names, key) {
			return nil
		}
		var field json.RawMessage
		if decoder.Decode(&field) != nil {
			return nil
		}
		fields[key] = field
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return nil
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil
	}
	return fields
}

func packedLimit(at string) error  { return fmt.Errorf("%w: %s", ErrPackedUnfinished, at) }
func packedReject(at string) error { return fmt.Errorf("%w: %s", ErrPackedRejected, at) }
