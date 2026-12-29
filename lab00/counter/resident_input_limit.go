package counter

import "errors"

// IsResidentInputLimit reports whether one error chain ends in the native
// resident input-byte limit. It does not accept string matches or joined causes.
func IsResidentInputLimit(err error) bool {
	for err != nil {
		if limit, ok := err.(residentLimit); ok {
			return limit == residentLimit("input_bytes")
		}
		err = errors.Unwrap(err)
	}
	return false
}
