package spec

// This file holds the covenant's one field encoding — the pinned form every
// identity and derivation renderer must speak, so two renderings of the same
// fields can never drift apart.

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"unicode/utf8"
)

// EncodeFields renders fields in the pinned identity form: each field's
// UTF-8 bytes, preceded by its four-byte big-endian byte count. Event
// identity, entropy request identity, and the lot commitment all speak it;
// any two renderings of the same fields must be the same bytes.
func EncodeFields(fields ...string) ([]byte, error) {
	var rendered bytes.Buffer
	for index, field := range fields {
		if !utf8.ValidString(field) {
			return nil, fmt.Errorf("field %d is not UTF-8", index)
		}
		if uint64(len(field)) > math.MaxUint32 {
			return nil, fmt.Errorf("field %d exceeds the four-byte length covenant", index)
		}
		var prefix [4]byte
		binary.BigEndian.PutUint32(prefix[:], uint32(len(field)))
		_, _ = rendered.Write(prefix[:])
		_, _ = rendered.WriteString(field)
	}
	return rendered.Bytes(), nil
}
