package earth

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/origin-realm/origin/world/earth/ocean"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// V3MaterialDirs names the five real input packs. Born worlds keep verified
// archive-local copies of just the selected geometry, terrain and forcing.
type V3MaterialDirs struct {
	Climate, Joint, Coast, IceSupport, Terrain string
}

type v3MaterialIdentity struct {
	InputSHA256       string `json:"input_sha256"`
	CoastSHA256       string `json:"coast_sha256"`
	IceSupportSHA256  string `json:"ice_support_sha256"`
	TerrainSHA256     string `json:"terrain_sha256"`
	RunoffSHA256      string `json:"runoff_sha256"`
	IceGeometrySHA256 string `json:"ice_geometry_sha256"`
}

type v3Materials struct {
	input          *ocean.Inputs
	wet            *wetstep.Solver
	topology       *wetstep.Topology
	runoff         runoff.RunoffBinding
	ice            water.IceSupportsV3
	routes         []wetstep.RouteBinding
	routeSourceSHA string
	identity       v3MaterialIdentity
}

func v3ArchiveDirs(out string) V3MaterialDirs {
	return V3MaterialDirs{
		Climate: filepath.Join(out, inputDirectory), Joint: filepath.Join(out, maskDirectory),
		Coast: filepath.Join(out, "wet-coast"), IceSupport: filepath.Join(out, "ice-support"),
		Terrain: filepath.Join(out, "runoff-terrain"),
	}
}

// Copy the immutable assets consumed by the approved five-degree V3-A law;
// the corresponding loaders verify every copied table, not just its name or
// containing folder. No source path from the creating machine is needed to
// reopen the archive. The larger independent resolution is not copied.
func copyV3Materials(source, archive V3MaterialDirs, input *ocean.Inputs) error {
	groups := []struct {
		from, to, manifest string
		files              []string
	}{
		{source.Climate, archive.Climate, ocean.ManifestFile, input.Files},
		{source.Joint, archive.Joint, ocean.JointMaskManifestFile, input.MaskFiles},
		{source.Coast, archive.Coast, "manifest.json", []string{"five_nodes.i8", "five_faces.i8", "five_source_node.i4", "source_point_area.i8", "source_basin.i4"}},
		{source.IceSupport, archive.IceSupport, "manifest.json", []string{"source_class.i1", "source_area_m2.i8", "source_ice_area_m2.i8", "source_lat.f8", "source_lon.f8"}},
		{source.Terrain, archive.Terrain, "manifest.json", []string{"orog_mm.i4", "source_point_index.i4"}},
	}
	for _, group := range groups {
		if err := copyMaterials(group.from, group.to, group.manifest, group.files); err != nil {
			return err
		}
	}
	return nil
}

func loadV3Materials(dirs V3MaterialDirs) (v3Materials, error) {
	if dirs.Climate == "" || dirs.Joint == "" || dirs.Coast == "" || dirs.IceSupport == "" || dirs.Terrain == "" {
		return v3Materials{}, errors.New("earth V3-A: climate, joint mask, coast, ice support and terrain packs are required")
	}
	in, err := ocean.LoadWithMask(dirs.Climate, dirs.Joint)
	if err != nil {
		return v3Materials{}, err
	}
	if in.Grid.Rows != 36 || in.Grid.Cols != 72 || in.JointMaskSHA256 == "" {
		return v3Materials{}, errors.New("earth V3-A: the first native profile takes only the real five-degree INM geometry")
	}
	topology, err := wetstep.LoadTopology(dirs.Coast, in.Grid, in.JointMaskSHA256)
	if err != nil {
		return v3Materials{}, err
	}
	ice, err := water.LoadIceSupportsV3(dirs.Coast, dirs.IceSupport, in.Grid)
	if err != nil {
		return v3Materials{}, err
	}
	terrain, err := runoff.LoadRunoffTopologyAtHead(dirs.Coast, dirs.IceSupport, dirs.Terrain, in.Grid,
		runoff.TerrainSeaHead{Known: true, MM: 0, Convention: "initial head at verified open-class Orog zero; absolute vertical datum unknown"})
	if err != nil {
		return v3Materials{}, err
	}
	if ice.CoastSHA256 != topology.SHA256() || terrain.CoastManifestSHA256 != topology.SHA256() ||
		terrain.IceSupportManifestSHA256 != ice.SupportSHA256 {
		return v3Materials{}, errors.New("earth V3-A: wet, dry and fixed-ice sources do not bind one shoreline")
	}
	routes := v3WetRoutes(terrain, ice)
	routeSource := v2Digest([]byte("soliii-globe-v3-route-sources/1\n" + terrain.SourceSHA256 + "\n" + ice.SourceSHA256 + "\n"))
	wet, err := wetstep.NewWithRouteEvidence(topology, routeSource, routes)
	if err != nil {
		return v3Materials{}, fmt.Errorf("earth V3-A: %w", err)
	}
	return v3Materials{input: in, wet: wet, topology: topology, runoff: terrain, ice: ice, routes: routes, routeSourceSHA: routeSource,
		identity: v3MaterialIdentity{
			InputSHA256: sourceIdentity(in).InputSHA256, CoastSHA256: topology.SHA256(), IceSupportSHA256: ice.SupportSHA256,
			TerrainSHA256: terrain.OrogManifestSHA256, RunoffSHA256: terrain.SourceSHA256, IceGeometrySHA256: ice.SourceSHA256,
		}}, nil
}

func v3WetRoutes(terrain runoff.RunoffBinding, ice water.IceSupportsV3) []wetstep.RouteBinding {
	marine := terrain.MarineBindings()
	routes := make([]wetstep.RouteBinding, 0, len(marine)+len(ice.Supports))
	for _, route := range marine {
		kind := wetstep.Runoff
		if route.ShelfDrain {
			kind = wetstep.ShelfDrain
		}
		routes = append(routes, wetstep.RouteBinding{ID: route.SupportEvidenceID,
			SourceSurfaceID: route.FromSurfaceID, WetNodeID: route.To.NodeID, Kind: kind, LocalRunoffOnly: route.LocalRunoffOnly})
	}
	for _, support := range ice.Supports {
		if support.Calving == nil {
			continue
		}
		routes = append(routes, wetstep.RouteBinding{ID: support.Calving.SupportEvidenceID,
			SourceSurfaceID: support.ID, WetNodeID: support.Calving.WetNodeID, Kind: wetstep.CalvedIceberg})
	}
	return routes
}
