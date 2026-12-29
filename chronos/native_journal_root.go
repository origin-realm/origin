package chronos

import (
	"crypto/sha256"
	"fmt"

	"github.com/origin-realm/origin/proto/spec"
)

// NativeJournalRoot computes the physical journal root of independently
// generated deeds, using the same record encoding as the native writer.
// It does not verify or confer authority on the supplied deeds.
func NativeJournalRoot(deeds []AionDecree) (spec.Hash, error) {
	h := sha256.New()
	for i := range deeds {
		line, err := marshalAionRecord(&deeds[i])
		if err != nil {
			return "", err
		}
		h.Write(line)
		h.Write([]byte{'\n'})
	}
	return spec.Hash(fmt.Sprintf("sha256:%x", h.Sum(nil))), nil
}
