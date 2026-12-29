package bridge

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

func validateAdmissionArgs(raw []byte) error {
	// Unmarshal into raw messages so number tokens keep their exact decimal
	// spelling. CanonicalJSON separately enforces duplicate-key and scalar
	// rules after this typed validation.
	var args map[string]json.RawMessage
	if err := json.Unmarshal(raw, &args); err != nil || args == nil {
		return fmt.Errorf("%w: admission args must be an object", ErrInvalidWire)
	}
	for _, value := range args {
		switch value[0] {
		case 't', 'f', '"':
			continue
		case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
			// The typed number encoder checks exact decimal arithmetic.
			continue
		}
		return fmt.Errorf("%w: admission arg must be an exact safe integer, boolean or enum string", ErrInvalidWire)
	}
	return nil
}

func appendAdmissionInteger(out []byte, number json.Number) ([]byte, error) {
	value, ok := exactSafeDecimalInteger(string(number))
	if !ok {
		return nil, &WireError{Code: "invalid_typed_integer"}
	}
	return strconv.AppendInt(out, value, 10), nil
}

// exactSafeDecimalInteger takes a syntactically valid JSON number token.
// Remove leading and trailing coefficient zeros before testing the decimal
// point. Never build an integer or allocation proportional to the exponent.
func exactSafeDecimalInteger(token string) (int64, bool) {
	const maxSafe = (1 << 53) - 1
	coefficient, exponent := strings.TrimPrefix(token, "-"), ""
	if index := strings.IndexAny(coefficient, "eE"); index >= 0 {
		coefficient, exponent = coefficient[:index], coefficient[index+1:]
	}
	whole, fraction, _ := strings.Cut(coefficient, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return 0, true
	}
	significant := strings.TrimRight(digits, "0")

	var shift int64
	if exponent != "" {
		var err error
		shift, err = strconv.ParseInt(exponent, 10, 64)
		if err != nil || shift < -int64(len(coefficient)) || shift > int64(len(coefficient))+16 {
			return 0, false
		}
	}
	zeros := shift - int64(len(fraction)) + int64(len(digits)-len(significant))
	if zeros < 0 || int64(len(significant))+zeros > 16 {
		return 0, false
	}

	// The bounded number of significant digits fits in uint64.
	magnitude, _ := strconv.ParseUint(significant, 10, 64)
	for range zeros {
		magnitude *= 10
	}
	if magnitude > maxSafe {
		return 0, false
	}
	integer := int64(magnitude)
	if token[0] == '-' {
		integer = -integer
	}
	return integer, true
}
