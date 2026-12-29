package v3

import "github.com/origin-realm/origin/world/earth/water/runoff"

// SourceAreaM2 exposes only the support actually bound by the ordinary runoff
// operator; a same-cell cloud candidate cannot name a larger or different area.
func (p *Physical) SourceAreaM2(origin runoff.RunoffOrigin) (int64, bool) {
	return p.intake.SourceAreaM2(origin)
}
