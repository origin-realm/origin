package cloudfalloutaudit

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	flow "github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	base "github.com/origin-realm/origin/world/earth/v3audit"
	"github.com/origin-realm/origin/world/earth/v3audit/internal/retainedcloud"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// FullSources binds the actual verified monthly input and world driver
// producer independently of FullTrace. A trace cannot authenticate its own
// forcing by repeating the same forged raw numbers in a second field.
type FullSources struct {
	ForcingAt func(cell, zeroBasedMonth int) model.Forcing
	DriversAt func(openingDay int64) []model.V2Drivers
}
type fullAuditor struct {
	binding     flow.Binding
	core        *base.Auditor
	wet         WetChecks
	wetSupports []wetstep.Support
	ice         []water.IceSupport
	iceAt       map[int]int
	sources     FullSources
}

// BindFull is the NEW full-cloud lane only. Its first physical scheme is the
// unchanged legacy wet control, not the not-yet-audited Simple ocean mode.
func BindFull(binding flow.Binding, topology *wetstep.Topology, routeSourceSHA string, routes []wetstep.RouteBinding, terrain runoff.RunoffBinding, ice water.IceSupportsV3, sources FullSources) (flow.AuditFull, error) {
	if topology == nil || sources.ForcingAt == nil || sources.DriversAt == nil {
		return nil, fmt.Errorf("C full audit: actual immutable materials/raw forcing/world-driver source missing")
	}
	seed := "soliii-globe-v3-route-sources/1\n" + terrain.SourceSHA256 + "\n" + ice.SourceSHA256 + "\n"
	expected := fmt.Sprintf("%x", sha256.Sum256([]byte(seed)))
	if routeSourceSHA != expected {
		return nil, fmt.Errorf("C full audit: route source was not derived from actual terrain/fixed raw assets")
	}
	a, err := base.NewWholeM2(topology, routes, terrain, ice)
	if err != nil {
		return nil, err
	}
	sites, err := a.CloudOriginalSites(binding.Layout)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(sites, binding.Sites) || len(binding.Columns) != len(binding.Layout.Cells) {
		return nil, fmt.Errorf("C full audit: cloud sites/columns differ from actual original physical geometry")
	}
	w, err := NewWetChecks(topology, routeSourceSHA, routes)
	if err != nil {
		return nil, err
	}
	b := binding
	b.Layout.Cells = slices.Clone(binding.Layout.Cells)
	b.Columns = slices.Clone(binding.Columns)
	b.Sites = slices.Clone(sites)
	f := &fullAuditor{binding: b, core: a, wet: w, wetSupports: topology.Nodes(), ice: slices.Clone(ice.Supports), iceAt: make(map[int]int), sources: sources}
	for i, s := range f.ice {
		f.iceAt[s.ID] = i
	}
	return f.audit, nil
}

func (f *fullAuditor) identity(before, after flow.State, t flow.FullTrace) error {
	n := len(f.binding.Layout.Cells)
	id := before.Identity
	if n == 0 || len(before.Core.Dry) != n || len(before.Clouds) != n || len(before.Carry) != n || len(after.Core.Dry) != n || len(after.Clouds) != n || len(after.Carry) != n || len(t.Cells) != n || len(t.Forcing) != n || len(t.Drivers) != n || len(t.FinalTemperature) != n || before.Core.Day < 0 || before.Core.Day == int64(^uint64(0)>>1) || after.Core.Day != before.Core.Day+1 || t.CoreState.Day != after.Core.Day || t.OpeningCut == "" || before.Identity != after.Identity {
		return fmt.Errorf("C full audit: actual common day/cut/identity/cloud scope differs")
	}
	for _, s := range []string{id.PostAdjustment.BPhysicsSHA256, id.PostAdjustment.BAtmosphereSHA256, id.PostAdjustment.BPhysicalD0SHA256, id.PostAdjustment.ColumnsSHA256, id.PostAdjustment.CloudCodeSHA256, id.PostAdjustment.WindowRecipeSHA256, id.FalloutCodeSHA256, id.SitesSHA256, id.ReceiverCodeSHA256, t.CoreStateSHA256, t.BeforePSHA256} {
		if !retainedcloud.Digest(s) {
			return fmt.Errorf("C full audit: missing/noncanonical law/source identity")
		}
	}
	body, err := json.Marshal(f.binding.Sites)
	if err != nil {
		return err
	}
	siteSHA := fmt.Sprintf("%x", sha256.Sum256(append([]byte("ORIGIN-C-FALLOUT-B-SITES/1\x00"), body...)))
	if id.LandingPolicyID != flow.FullLandingPolicy || id.ReceiverCodeSHA256 != flow.LockedReceiverCodeSHA256 || id.FalloutRecipeID != falloutRecipe || id.FalloutCodeSHA256 != "e252c0a70f115862072870b72864d4df8f11710922c15ef835ecacca11c7bf6e" || id.SitesSHA256 != siteSHA || id.PostAdjustment.ColumnsSHA256 != retainedcloud.ColumnsSHA(f.binding.Columns) || id.PostAdjustment.CloudCodeSHA256 != "3dda721310b65eb6334b33fc125f04eae2cbedbfeb9c38d60787c65b0a0f7df9" || id.PostAdjustment.CloudRecipeID != "exp8400-lapse6p5-top190-mk2005-mixed15-p96/v1" || id.PostAdjustment.FalloutPolicyID != "inactive-retain-cloud/v1" || id.PostAdjustment.WindowRecipeSHA256 != retainedcloud.WindowRecipe() {
		return fmt.Errorf("C full audit: new finite/receiver or post-held law changed without its separate identity")
	}
	if before.Core.Wet.Scheme != "origin.earth.wetstep/1" || after.Core.Wet.Scheme != "origin.earth.wetstep/1" {
		return fmt.Errorf("C full audit blocker: Simple ocean/Detached state is outside this single-variable legacy-wet identity")
	}
	for i, p := range before.Clouds {
		if p.LiquidKg < 0 || p.IceKg < 0 || p.LiquidKg == 0 && before.Carry[i].Liquid != (cloud.DyadicFractionV3{}) || p.IceKg == 0 && before.Carry[i].Ice != (cloud.DyadicFractionV3{}) {
			return fmt.Errorf("C full audit: invalid old cloud pool or exhausted phase age")
		}
	}
	if retainedcloud.LegacyCoreSHA(t.CoreState) != t.CoreStateSHA256 || retainedcloud.LegacyCoreSHA(t.OriginalSeam.Core) != t.BeforePSHA256 {
		return fmt.Errorf("C full audit: actual pre-P/ordinary-core cut was replaced by a claimed state SHA")
	}
	if before.Core.Day == 0 {
		if retainedcloud.LegacyCoreSHA(before.Core) != id.PostAdjustment.BPhysicalD0SHA256 {
			return fmt.Errorf("C full audit: physical D0 is not the same exact bound B D0")
		}
		for i := range before.Clouds {
			if before.Clouds[i].LiquidKg != 0 || before.Clouds[i].IceKg != 0 || before.Carry[i] != (cloud.FalloutCarryV3{}) {
				return fmt.Errorf("C full audit: new identity imported nonzero clouds/age at the identical physical D0")
			}
		}
	}
	day := int(before.Core.Day % 365)
	month := 0
	for _, days := range []int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31} {
		if day < days {
			break
		}
		day -= days
		month++
	}
	for cell := range t.Forcing {
		if t.Forcing[cell] != f.sources.ForcingAt(cell, month) {
			return fmt.Errorf("C full audit: trace raw forcing differs from digest-verified original input/month")
		}
	}
	if !reflect.DeepEqual(t.Drivers, f.sources.DriversAt(before.Core.Day)) {
		return fmt.Errorf("C full audit: world calendar/gases/solar drivers differ from actual bound law")
	}
	if !reflect.DeepEqual(t.OriginalSeam.Prepared, t.Core.Prepared) || !reflect.DeepEqual(t.OriginalSeam.Air, t.Core.Air) || !slices.Equal(t.OriginalSeam.Requests, t.Core.Prepared.Requests) || t.OriginalSeam.OpeningCut != t.OpeningCut || t.Core.OpeningCut != t.OpeningCut || t.OriginalSeam.BeforePSHA256 != t.BeforePSHA256 || t.OriginalSeam.Core.Day != before.Core.Day {
		return fmt.Errorf("C full audit: original E/air/raw request was changed or completed B rewound")
	}
	return nil
}
