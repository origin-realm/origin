package runauthority

import (
	"fmt"
	"unicode/utf8"

	bridge "github.com/origin-realm/origin/bridge/v1"
)

// ExpectedOpenRunRef projects the native identity for a validated request
// and a trusted, known open principal. It neither authenticates nor proves a
// birth; use ReplayOpenRun to check the exact retained request and principal.
func ExpectedOpenRunRef(request bridge.OpenRunRequest, principal string) (bridge.RunRef, error) {
	if _, err := bridge.MarshalRequest(request); err != nil {
		return bridge.RunRef{}, err
	}
	if principal == "" || !utf8.ValidString(principal) {
		return bridge.RunRef{}, fmt.Errorf("%w: native run projection needs a nonempty UTF-8 principal", bridge.ErrInvalidWire)
	}
	return openRunRef(request.WorldID, principal, request.Key), nil
}
