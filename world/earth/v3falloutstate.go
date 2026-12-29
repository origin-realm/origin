package earth

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
)

// The original C-held hash is not changed. Scheduled fallout inventory and
// its two numerical carries are bound in a separate native state domain.
func hashV3FalloutState(state cloudfallout.State) (string, error) {
	if len(state.Clouds) == 0 || len(state.Clouds) != len(state.Core.Dry) || len(state.Carry) != len(state.Clouds) {
		return "", errors.New("earth V3 fallout: core, cloud pools and carries must cover the same grid")
	}
	identity, err := json.Marshal(state.Identity)
	if err != nil {
		return "", err
	}
	digest := sha256.New()
	out := bufio.NewWriter(digest)
	w := v3StateWriter{target: out}
	w.label(cloudfallout.StateScheme)
	w.label(string(identity))
	w.label(hashV3State(state.Core))
	w.words(int64(len(state.Clouds)))
	for i, stock := range state.Clouds {
		carry := state.Carry[i]
		if stock.LiquidKg < 0 || stock.IceKg < 0 ||
			stock.LiquidKg == 0 && carry.Liquid.Shift != 0 || stock.IceKg == 0 && carry.Ice.Shift != 0 {
			return "", fmt.Errorf("earth V3 fallout: cell %d has a negative cloud stock or carry without that phase", i)
		}
		if err := cloudfallout.ValidateCarry(carry); err != nil {
			return "", fmt.Errorf("earth V3 fallout: cell %d: %w", i, err)
		}
		w.words(stock.LiquidKg, stock.IceKg, int64(carry.Liquid.Shift), int64(carry.Ice.Shift))
		w.label(carry.Liquid.NumeratorHex)
		w.label(carry.Ice.NumeratorHex)
	}
	// Every write targets sha256 through a buffer; neither can fail.
	out.Flush()
	return hex.EncodeToString(digest.Sum(nil)), nil
}
