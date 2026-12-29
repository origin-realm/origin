package kernel

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/proto/spec"
)

// RankedPrayer carries the only declared priority available to the ordered
// phase. Resident prayers have priority zero because Prayer declares none.
type RankedPrayer struct {
	Prayer   spec.Prayer
	Priority int64
}

var originRank = map[spec.IntentOrigin]int{
	spec.OriginWorldDriver:    0,
	spec.OriginWorldLaw:       1,
	spec.OriginBoundary:       2,
	spec.OriginResidentWill:   3,
	spec.OriginAdministrative: 4,
}

// OrderPrayers applies the fixed origin rank, descending declared
// priority, ascending prayer identity, and moment rotation of exact ties.
func OrderPrayers(moment spec.WorldMoment, offered []RankedPrayer) ([]RankedPrayer, error) {
	identities := make(map[spec.PrayerID]struct{}, len(offered))
	order := make([]int, len(offered))
	for i := range offered {
		prayer := &offered[i].Prayer
		if err := prayer.Sanctify(); err != nil {
			return nil, fmt.Errorf("kernel: ordered phase refuses malformed prayer: %w", err)
		}
		if _, repeated := identities[prayer.IntentID]; repeated {
			return nil, fmt.Errorf("kernel: ordered phase refuses repeated prayer identity %q", prayer.IntentID)
		}
		identities[prayer.IntentID] = struct{}{}
		if _, known := originRank[prayer.Origin]; !known {
			return nil, fmt.Errorf("kernel: ordered phase refuses origin %q", prayer.Origin)
		}
		order[i] = i
	}

	// Sort indices, not the caller's slice. Unique IDs make this a total order.
	compareGroup := func(i, j int) int {
		a, b := &offered[i], &offered[j]
		if a.Prayer.Origin != b.Prayer.Origin {
			return cmp.Compare(originRank[a.Prayer.Origin], originRank[b.Prayer.Origin])
		}
		return cmp.Compare(b.Priority, a.Priority)
	}
	slices.SortFunc(order, func(i, j int) int {
		if c := compareGroup(i, j); c != 0 {
			return c
		}
		return cmp.Compare(offered[i].Prayer.IntentID, offered[j].Prayer.IntentID)
	})

	ordered := make([]RankedPrayer, 0, len(offered))
	for len(order) > 0 {
		n := 1
		for n < len(order) && compareGroup(order[0], order[n]) == 0 {
			n++
		}
		// A member at position p used to sort at (p - moment) mod n.
		// Emit the same order directly: the suffix at moment mod n, then the prefix.
		start := int(moment % spec.WorldMoment(n))
		for _, i := range order[start:n] {
			ordered = append(ordered, offered[i])
		}
		for _, i := range order[:start] {
			ordered = append(ordered, offered[i])
		}
		order = order[n:]
	}
	return ordered, nil
}
