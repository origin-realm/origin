package cloudfalloutaudit

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3audit/internal/retainedcloud"
)

// Birth projection proves a new all-zero-six-word Simple D0 has precisely
// the pinned old B physical values. It does NOT migrate or hash the real
// authoritative opening under /1; that remains Simple and uses the stable encoding.
func stableBirthProjection(s v3.State) (string, error) {
	if s.Day != 0 || s.Wet.Scheme != "origin.earth.wetstep/simple-float-1" {
		return "", fmt.Errorf("C stable audit: birth is not a fresh Simple D0")
	}
	for i, n := range s.Wet.Nodes {
		if n.DetachedSnowKg != 0 || n.DetachedSnowSensibleJ != (model.WideJ{}) || n.DetachedProvedKg != 0 || n.DetachedPatchLo != 0 || n.DetachedPatchHi != 0 {
			return "", fmt.Errorf("C stable audit: birth imported detached/proof material at node=%d", i)
		}
	}
	projected := s
	projected.Wet.Scheme = "origin.earth.wetstep/1"
	return retainedcloud.StableCoreSHA(projected), nil
}
