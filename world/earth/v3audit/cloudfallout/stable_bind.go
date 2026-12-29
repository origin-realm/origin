package cloudfalloutaudit

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	flow "github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	base "github.com/origin-realm/origin/world/earth/v3audit"
	"github.com/origin-realm/origin/world/earth/v3audit/internal/retainedcloud"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// StableDrainageBirthSources carries the original route evidence loaded from
// the archive before selecting the static drainage table. No state or claimed
// digest of the original wet route index comes from the producer's trace.
type StableDrainageBirthSources struct {
	RunoffSHA256 string
	Routes       []wetstep.RouteBinding
}

// StableLGMBirth binds the exact D0 derived from archive-local material and
// still proves the unchanged B ancestor under the original route projection.
type StableLGMBirth struct {
	Original       v3.State
	OriginalSHA256 string
	OpeningSHA256  string
}

type stableBirthRouteIDs struct {
	runoff, wet string
}

type stableBirthRoutePair struct {
	original, conditioned stableBirthRouteIDs
}

type stableFullAuditor struct {
	binding     flow.Binding
	core        *base.Auditor
	wet         WetChecks
	wetSupports []wetstep.Support
	ice         []water.IceSupport
	iceAt       map[int]int
	sources     FullSources
	simple      *base.WetAuditor
	birthRoutes stableBirthRoutePair
	lgmBirthSHA string
}

// BindStable is the explicit NEW Simple plus all-eight true-receiver policy.
// No legacy binder, identity or default path is changed or used as fallback.
func BindStable(binding flow.Binding, topology *wetstep.Topology, routeSourceSHA string, routes []wetstep.RouteBinding, terrain runoff.RunoffBinding, ice water.IceSupportsV3, sources FullSources, pairedBirth *StableDrainageBirthSources) (flow.AuditFull, error) {
	return bindStable(binding, topology, routeSourceSHA, routes, terrain, ice, sources, pairedBirth, nil)
}

func BindStableLGM(binding flow.Binding, topology *wetstep.Topology, routeSourceSHA string, routes []wetstep.RouteBinding, terrain runoff.RunoffBinding, ice water.IceSupportsV3, sources FullSources, pairedBirth *StableDrainageBirthSources, lgm StableLGMBirth) (flow.AuditFull, error) {
	return bindStable(binding, topology, routeSourceSHA, routes, terrain, ice, sources, pairedBirth, &lgm)
}

func bindStable(binding flow.Binding, topology *wetstep.Topology, routeSourceSHA string, routes []wetstep.RouteBinding, terrain runoff.RunoffBinding, ice water.IceSupportsV3, sources FullSources, pairedBirth *StableDrainageBirthSources, lgm *StableLGMBirth) (flow.AuditFull, error) {
	if topology == nil || sources.ForcingAt == nil || sources.DriversAt == nil {
		return nil, fmt.Errorf("C full audit: actual immutable materials/raw forcing/world-driver source missing")
	}
	if routeSourceSHA != stableRouteSource(terrain.SourceSHA256, ice.SourceSHA256) {
		return nil, fmt.Errorf("C full audit: route source was not derived from actual terrain/fixed raw assets")
	}
	if (terrain.Drainage != nil) != (pairedBirth != nil) {
		return nil, fmt.Errorf("C full audit: static drainage requires the original paired B routes, and only static drainage can rebind them")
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
	wa, err := base.NewWet(topology, routeSourceSHA, routes)
	if err != nil {
		return nil, err
	}
	w := WetChecks{Opening: wa.CheckQuoteSimple}
	b := binding
	b.Layout.Cells = slices.Clone(binding.Layout.Cells)
	b.Columns = slices.Clone(binding.Columns)
	b.Sites = slices.Clone(sites)
	f := &stableFullAuditor{binding: b, core: a, wet: w, wetSupports: topology.Nodes(), ice: slices.Clone(ice.Supports), iceAt: make(map[int]int), sources: sources, simple: wa}
	if pairedBirth != nil {
		if !retainedcloud.Digest(pairedBirth.RunoffSHA256) || pairedBirth.RunoffSHA256 == terrain.SourceSHA256 {
			return nil, fmt.Errorf("C full audit: original paired B runoff source missing or unchanged")
		}
		legacy, err := base.NewWet(topology, stableRouteSource(pairedBirth.RunoffSHA256, ice.SourceSHA256), pairedBirth.Routes)
		if err != nil {
			return nil, fmt.Errorf("C full audit: original paired B wet routes: %w", err)
		}
		f.birthRoutes = stableBirthRoutePair{
			original:    stableBirthRouteIDs{pairedBirth.RunoffSHA256, legacy.RouteSHA256()},
			conditioned: stableBirthRouteIDs{terrain.SourceSHA256, wa.RouteSHA256()},
		}
	}
	if lgm != nil {
		if !retainedcloud.Digest(lgm.OpeningSHA256) {
			return nil, fmt.Errorf("C full audit: no exact stable LGM D0 lock")
		}
		if err := f.birthRoutes.check(lgm.Original, lgm.OriginalSHA256); err != nil {
			return nil, fmt.Errorf("C full audit: LGM lost its independently verified B ancestor: %w", err)
		}
		f.lgmBirthSHA = lgm.OpeningSHA256
	}
	for i, s := range f.ice {
		f.iceAt[s.ID] = i
	}
	return f.audit, nil
}

func stableRouteSource(runoffSHA, iceSHA string) string {
	seed := "soliii-globe-v3-route-sources/1\n" + runoffSHA + "\n" + iceSHA + "\n"
	return fmt.Sprintf("%x", sha256.Sum256([]byte(seed)))
}

func (p stableBirthRoutePair) check(s v3.State, pinnedB string) error {
	if p.conditioned.runoff != "" {
		if s.RunoffSHA256 != p.conditioned.runoff || s.Wet.RouteSHA256 != p.conditioned.wet {
			return fmt.Errorf("C full audit: physical D0 does not use the bound static runoff and wet route identities")
		}
		// Replace only the two route identities in this by-value projection.
		// The old B lock still authenticates all stocks, the wet graph and
		// pressure remainder, and the unchanged fixed-ice support identity.
		s.RunoffSHA256 = p.original.runoff
		s.Wet.RouteSHA256 = p.original.wet
	}
	birthSHA, err := stableBirthProjection(s)
	if err != nil {
		return err
	}
	if birthSHA != pinnedB {
		return fmt.Errorf("C full audit: physical D0 is not the same exact bound B D0")
	}
	return nil
}

func (f *stableFullAuditor) identity(before, after flow.State, t flow.FullTrace) error {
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
	if id.LandingPolicyID != flow.MaterialLandingPolicy || id.ReceiverCodeSHA256 != flow.MaterialReceiverCodeSHA256 || id.ExtraPolicyID != "old-cloud-local-receiver-first-phase-extra/1" || !id.BareExtraLiquid || !id.BareExtraIce || !id.GroundedExtraLiquid || !id.GroundedExtraIce || !id.WetExtraLiquid || !id.WetExtraIce || !id.ShelfExtraLiquid || !id.ShelfExtraIce || id.FalloutRecipeID != falloutRecipe || id.FalloutCodeSHA256 != "e252c0a70f115862072870b72864d4df8f11710922c15ef835ecacca11c7bf6e" || id.SitesSHA256 != siteSHA || id.PostAdjustment.ColumnsSHA256 != retainedcloud.ColumnsSHA(f.binding.Columns) || id.PostAdjustment.CloudCodeSHA256 != "3dda721310b65eb6334b33fc125f04eae2cbedbfeb9c38d60787c65b0a0f7df9" || id.PostAdjustment.CloudRecipeID != "exp8400-lapse6p5-top190-mk2005-mixed15-p96/v1" || id.PostAdjustment.FalloutPolicyID != "inactive-retain-cloud/v1" || id.PostAdjustment.WindowRecipeSHA256 != retainedcloud.WindowRecipe() {
		return fmt.Errorf("C full audit: new finite/receiver or post-held law changed without its separate identity")
	}
	if before.Core.Wet.Scheme != "origin.earth.wetstep/simple-float-1" || after.Core.Wet.Scheme != before.Core.Wet.Scheme || t.Receivers.WetMode != flow.SimpleWetContactMode {
		return fmt.Errorf("C stable audit: new Simple mode and explicit contact receipts required")
	}
	for i, p := range before.Clouds {
		if p.LiquidKg < 0 || p.IceKg < 0 || p.LiquidKg == 0 && before.Carry[i].Liquid != (cloud.DyadicFractionV3{}) || p.IceKg == 0 && before.Carry[i].Ice != (cloud.DyadicFractionV3{}) {
			return fmt.Errorf("C full audit: invalid old cloud pool or exhausted phase age")
		}
	}
	if retainedcloud.StableCoreSHA(t.CoreState) != t.CoreStateSHA256 || retainedcloud.StableCoreSHA(t.OriginalSeam.Core) != t.BeforePSHA256 {
		return fmt.Errorf("C full audit: actual pre-P/ordinary-core cut was replaced by a claimed state SHA")
	}
	if before.Core.Day == 0 {
		if err := f.checkPhysicalBirth(before.Core, id.PostAdjustment.BPhysicalD0SHA256); err != nil {
			return err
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

func (f *stableFullAuditor) checkPhysicalBirth(s v3.State, identitySHA string) error {
	if f.lgmBirthSHA == "" {
		return f.birthRoutes.check(s, identitySHA)
	}
	if identitySHA != f.lgmBirthSHA || retainedcloud.StableCoreSHA(s) != f.lgmBirthSHA {
		return fmt.Errorf("C full audit: physical D0 differs from the bound LGM opening")
	}
	return nil
}
