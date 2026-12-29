package nextgate

import (
	"sort"
	"strings"
)

// InstallationGaps names only structural inventory/codec/source-support gaps.
// An external CO2 witness or optional true SST may still remain unavailable in
// a correctly wired diagnostic; neither can manufacture missing state words.
func (o *Observer) InstallationGaps() []string {
	var result []string
	for id, reason := range o.unavailable {
		structural := false
		for _, prefix := range []string{"role.", "field.", "field-source.", "carry.", "partner.", "alias.", "support.", "retention.", "source.plan", "source.birth", "birth.live-carbon", "domain.global-five-degree", "archive.horizon"} {
			structural = structural || strings.HasPrefix(id, prefix)
		}
		for _, capability := range []string{"complete-native-state-codec", "all-numerical-carries", "fixed-physical-supports", "final-C-air-H-and-bound-capacity", "fixed-nonleap-365-day-forcing-calendar"} {
			structural = structural || id == "capability."+capability
		}
		if structural {
			result = append(result, id+": "+reason)
		}
	}
	sort.Strings(result)
	return result
}
