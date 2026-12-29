package runoff

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const drainageSchema = "soliii-runoff-drainage/v1"

// DrainageKind describes the destination of a complete static path, not the
// surface type of its intake or the state of any day's receiving water.
type DrainageKind string

const (
	DrainageExternal          DrainageKind = "external"
	DrainageEndorheic         DrainageKind = "endorheic"
	DrainageUnknown           DrainageKind = "unknown"
	DrainageLocalMarineClosed DrainageKind = "local_marine_closed"
)

const (
	drainageExternal uint8 = iota + 1
	drainageEndorheic
	drainageUnknown
	drainageLocalMarineClosed
)

var drainageKinds = [...]DrainageKind{"", DrainageExternal, DrainageEndorheic, DrainageUnknown, DrainageLocalMarineClosed}

// DrainageEvidence identifies immutable inputs and how their use is licensed.
// A hydrography source may support a modeled edge not seen in the raw mean
// elevations. A terrain source can document an original D4 edge or a gap, not
// turn a numerically retained pit into evidence of a named inland basin.
type DrainageEvidence struct {
	ID           string `json:"id"`
	Source       string `json:"source"`
	SourceSHA256 string `json:"source_sha256"`
	License      string `json:"license"`
	Method       string `json:"method"`
	Role         string `json:"role"`
}

type drainageManifest struct {
	Schema                   string             `json:"schema"`
	Rows                     int                `json:"raw_rows"`
	Cols                     int                `json:"raw_cols"`
	OrogManifestSHA256       string             `json:"orog_manifest_sha256"`
	CoastManifestSHA256      string             `json:"coast_manifest_sha256"`
	IceSupportManifestSHA256 string             `json:"ice_support_manifest_sha256"`
	RoutesSHA256             string             `json:"routes_sha256"`
	Evidence                 []DrainageEvidence `json:"evidence"`
	LocalOutlets             []localOutletSpec  `json:"local_outlets,omitempty"`
	Artifacts                []drainageArtifact `json:"artifacts,omitempty"`
	IceSurfaceRouting        *iceSurfaceRouting `json:"ice_surface_routing,omitempty"`
	IceFedRedirect           *iceFedRedirect    `json:"ice_fed_redirect,omitempty"`
}

type iceSurfaceRouting struct {
	BaselineManifestSHA256 string `json:"baseline_manifest_sha256"`
	ProofFile              string `json:"proof_file"`
}

// IceDrainageBaseline locks the annual predecessor's non-ice routing. The
// caller must supply trusted digests, not ones proposed by the new manifest.
type IceDrainageBaseline struct {
	ManifestSHA256     string
	BareRoutesSHA256   string
	LocalOutletsSHA256 string
	Redirect           *IceRedirectBaseline
}

type drainageArtifact struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}

// Required numbers use pointers so omission cannot stand for a measured zero.
type localOutletSpec struct {
	FromRawID     *int   `json:"from_raw_id"`
	WetRawID      *int   `json:"wet_raw_id"`
	WetNodeID     *int   `json:"wet_node_id"`
	SourceBasinID *int   `json:"source_basin_id"`
	SillMM        *int64 `json:"sill_mm"`
	InitialHeadMM *int64 `json:"initial_head_mm"`
	Datum         string `json:"datum"`
	EvidenceID    string `json:"evidence_id"`
}

// DrainageAssignment gives the model's complete destination and evidence for
// one original terrain point. -1 is the absence of a next land or wet face.
// WetRawID is present only at the final land point of a marine path. The
// destination wet identities, when present, describe its last face from
// anywhere upstream, not a destination the source can pay directly.
type DrainageAssignment struct {
	Kind                               DrainageKind
	Surface                            TerrainSurface
	NextRawID, TerminalRawID, WetRawID int
	DestinationWetRawID                int
	WetNodeID, WetBasinID              int
	StepsToDestination                 int // includes the last face into wet stock, if any
	DestinationID                      string
	Evidence                           DrainageEvidence
	Basis                              string // "source" or "inferred"
}

// DrainageTable retains immutable raw-point attribution in graph order.
type DrainageTable struct {
	manifestSHA  string
	entries      []drainageEntry
	position     []int32 // index plus one; zero is not a terrain point
	destinations []string
	evidence     []DrainageEvidence
	localOutlets map[int]localOutletSpec
	terminalWet  map[int32]Receiver
	iceSurface   bool
	iceRedirect  map[int]string // all points in the original two ice catchments, including points left on the original path
}

type drainageEntry struct {
	next, terminal, wet int32
	steps               int32
	destination         int32
	evidence            int32
	kind                uint8
	surface             TerrainSurface
	source              bool
	originalTerminal    bool
}

func (r drainageEntry) pond() bool {
	return r.next == -1 && (r.kind == drainageEndorheic || (r.kind == drainageUnknown && r.originalTerminal))
}

func (d *DrainageTable) SHA256() string {
	if d == nil {
		return ""
	}
	return d.manifestSHA
}

// IceSurfaceRouting is set only after the new immutable evidence and the
// predecessor's unchanged bare/closed-shore routing have been checked.
func (d *DrainageTable) IceSurfaceRouting() bool { return d != nil && d.iceSurface }

func (d *DrainageTable) At(rawID int) (DrainageAssignment, bool) {
	if d == nil || rawID < 0 || rawID >= len(d.position) || d.position[rawID] == 0 {
		return DrainageAssignment{}, false
	}
	row := d.entries[d.position[rawID]-1]
	basis := "inferred"
	if row.source {
		basis = "source"
	}
	assignment := DrainageAssignment{
		Kind: drainageKinds[row.kind], Surface: row.surface, Basis: basis,
		NextRawID: int(row.next), TerminalRawID: int(row.terminal), WetRawID: int(row.wet),
		DestinationWetRawID: int(d.entries[d.index(row.terminal)].wet), WetNodeID: -1, WetBasinID: -1,
		StepsToDestination: int(row.steps), DestinationID: d.destinations[row.destination], Evidence: d.evidence[row.evidence],
	}
	if assignment.DestinationWetRawID >= 0 {
		terminal := d.terminalWet[row.terminal]
		assignment.WetNodeID, assignment.WetBasinID = terminal.NodeID, terminal.BasinID
	}
	return assignment, true
}

// LocalHeadAt reports the checked sill and initial receiving level in their
// declared common datum. It does not grant sea connectivity or report a
// dynamic opening water level.
func (d *DrainageTable) LocalHeadAt(rawID int) (sillMM, initialHeadMM int64, datum string, exists bool) {
	if d != nil {
		if proof, ok := d.localOutlets[rawID]; ok {
			return *proof.SillMM, *proof.InitialHeadMM, proof.Datum, true
		}
	}
	return 0, 0, "", false
}

func openDrainageFile(dir, name string) (*os.File, error) {
	path := filepath.Join(dir, name)
	entry, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !entry.Mode().IsRegular() {
		return nil, fmt.Errorf("runoff: drainage file %q is not a regular file", name)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(entry, opened) {
		f.Close()
		return nil, fmt.Errorf("runoff: drainage file %q changed while opening", name)
	}
	return f, nil
}

func readDrainageManifest(dir, expectedSHA256 string) (drainageManifest, error) {
	if !drainageDigest(expectedSHA256) {
		return drainageManifest{}, fmt.Errorf("runoff: drainage needs the predeclared manifest SHA-256")
	}
	f, err := openDrainageFile(dir, "manifest.json")
	if err != nil {
		return drainageManifest{}, fmt.Errorf("runoff: open drainage manifest: %w", err)
	}
	defer f.Close()
	body, err := io.ReadAll(f)
	if err != nil {
		return drainageManifest{}, fmt.Errorf("runoff: read drainage manifest: %w", err)
	}
	if sum := sha256.Sum256(body); hex.EncodeToString(sum[:]) != expectedSHA256 {
		return drainageManifest{}, fmt.Errorf("runoff: drainage manifest does not match the predeclared SHA-256")
	}
	var manifest drainageManifest
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return drainageManifest{}, fmt.Errorf("runoff: decode drainage manifest: %w", err)
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF {
		return drainageManifest{}, fmt.Errorf("runoff: unexpected data after drainage manifest")
	}
	if manifest.Schema != drainageSchema || !drainageDigest(manifest.RoutesSHA256) {
		return drainageManifest{}, fmt.Errorf("runoff: unknown drainage schema or invalid routes SHA-256")
	}
	return manifest, nil
}

// DrainageArchiveFiles checks a source evidence package before birth and
// returns the payload names to copy alongside manifest.json. The archive
// loader checks their contents again and never needs the original directory.
func DrainageArchiveFiles(dir, expectedSHA256 string) ([]string, error) {
	manifest, err := readDrainageManifest(dir, expectedSHA256)
	if err != nil {
		return nil, err
	}
	if len(manifest.Artifacts) == 0 {
		return nil, fmt.Errorf("runoff: the archive drainage pack must carry its pinned evidence files")
	}
	return verifyDrainageArtifacts(dir, manifest.Artifacts)
}

func verifyDrainageArtifacts(dir string, artifacts []drainageArtifact) ([]string, error) {
	files := make([]string, 1, len(artifacts)+1)
	files[0] = "routes.csv"
	seen := map[string]bool{"manifest.json": true, "routes.csv": true}
	for _, a := range artifacts {
		folded := strings.ToLower(a.File)
		if !filepath.IsLocal(a.File) || !drainageName(a.File) || a.File == "." || strings.HasSuffix(a.File, ".") ||
			strings.ContainsAny(a.File, "/\\:") || seen[folded] || !drainageDigest(a.SHA256) {
			return nil, fmt.Errorf("runoff: invalid or duplicate drainage artifact %q", a.File)
		}
		seen[folded] = true
		files = append(files, a.File)
	}
	// Check the whole manifest-bound package, not an open-ended side directory.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	want := make(map[string]bool, len(files)+1)
	want["manifest.json"] = true
	for _, file := range files {
		want[file] = true
	}
	for _, entry := range entries {
		if !want[entry.Name()] || !entry.Type().IsRegular() {
			return nil, fmt.Errorf("runoff: unbound or non-regular drainage artifact %q", entry.Name())
		}
		delete(want, entry.Name())
	}
	for missing := range want {
		return nil, fmt.Errorf("runoff: missing drainage artifact %q", missing)
	}
	for _, a := range artifacts {
		f, err := openDrainageFile(dir, a.File)
		if err != nil {
			return nil, fmt.Errorf("runoff: open drainage artifact %q: %w", a.File, err)
		}
		hash := sha256.New()
		_, err = io.Copy(hash, f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("runoff: read drainage artifact %q: %w", a.File, err)
		}
		if hex.EncodeToString(hash.Sum(nil)) != a.SHA256 {
			return nil, fmt.Errorf("runoff: drainage artifact %q does not match its bound SHA-256", a.File)
		}
	}
	return files, nil
}

func loadDrainageTable(b RunoffBinding, dir, expectedSHA256 string, baseline *IceDrainageBaseline) (*DrainageTable, error) {
	manifest, err := readDrainageManifest(dir, expectedSHA256)
	if err != nil {
		return nil, err
	}
	if len(manifest.Artifacts) != 0 {
		if _, err := verifyDrainageArtifacts(dir, manifest.Artifacts); err != nil {
			return nil, err
		}
	}
	if (manifest.IceSurfaceRouting != nil) != (baseline != nil) {
		return nil, fmt.Errorf("runoff: ice-surface routing requires its own reviewed manifest version")
	}
	var redirectBaseline *IceRedirectBaseline
	if baseline != nil {
		redirectBaseline = baseline.Redirect
	}
	redirect, err := bindIceRedirect(dir, manifest, redirectBaseline)
	if err != nil {
		return nil, err
	}
	bareHash := sha256.New()
	var bareWriter *csv.Writer
	if baseline != nil {
		spec := manifest.IceSurfaceRouting
		if !drainageDigest(baseline.ManifestSHA256) || spec.BaselineManifestSHA256 != baseline.ManifestSHA256 ||
			!drainageDigest(baseline.BareRoutesSHA256) || !drainageDigest(baseline.LocalOutletsSHA256) ||
			spec.ProofFile != "ice-routing.json" || !slices.ContainsFunc(manifest.Artifacts, func(a drainageArtifact) bool { return a.File == spec.ProofFile }) {
			return nil, fmt.Errorf("runoff: ice routes do not bind the reviewed predecessor and proof artifact")
		}
		local, err := json.Marshal(manifest.LocalOutlets)
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(local)) != baseline.LocalOutletsSHA256 {
			return nil, fmt.Errorf("runoff: ice routes also changed the predecessor's local wet permissions")
		}
		bareWriter = csv.NewWriter(bareHash)
	}
	graph := b.Graph
	if manifest.Rows != graph.Rows || manifest.Cols != graph.Cols ||
		!drainageDigest(b.OrogManifestSHA256) || manifest.OrogManifestSHA256 != b.OrogManifestSHA256 ||
		!drainageDigest(b.CoastManifestSHA256) || manifest.CoastManifestSHA256 != b.CoastManifestSHA256 ||
		!drainageDigest(b.IceSupportManifestSHA256) || manifest.IceSupportManifestSHA256 != b.IceSupportManifestSHA256 ||
		len(manifest.Evidence) == 0 || len(manifest.Evidence) > math.MaxInt32 {
		return nil, fmt.Errorf("runoff: drainage manifest does not bind this source mesh and evidence")
	}
	evidenceIndex := make(map[string]int32, len(manifest.Evidence))
	for i, e := range manifest.Evidence {
		if !drainageName(e.ID) || !drainageName(e.Source) || !drainageDigest(e.SourceSHA256) ||
			!drainageName(e.License) || !drainageName(e.Method) || !validDrainageEvidenceRole(e.Role, baseline != nil, redirect != nil) {
			return nil, fmt.Errorf("runoff: incomplete drainage evidence %q", e.ID)
		}
		if _, exists := evidenceIndex[e.ID]; exists {
			return nil, fmt.Errorf("runoff: duplicate drainage evidence %q", e.ID)
		}
		evidenceIndex[e.ID] = int32(i)
	}
	d := &DrainageTable{
		manifestSHA: expectedSHA256, entries: make([]drainageEntry, len(graph.Nodes)),
		position: make([]int32, graph.Rows*graph.Cols), evidence: manifest.Evidence, destinations: []string{""},
		localOutlets: make(map[int]localOutletSpec, len(manifest.LocalOutlets)),
		iceSurface:   baseline != nil,
	}
	for _, spec := range manifest.LocalOutlets {
		evidence, exists := evidenceIndex[spec.EvidenceID]
		if !exists || manifest.Evidence[evidence].Role != "lgm_strait" || !drainageName(spec.Datum) ||
			spec.FromRawID == nil || spec.WetRawID == nil || spec.WetNodeID == nil || spec.SourceBasinID == nil ||
			spec.SillMM == nil || spec.InitialHeadMM == nil || *spec.InitialHeadMM >= *spec.SillMM {
			return nil, fmt.Errorf("runoff: local drainage outlet lacks source-bound geography, sill or explicit head datum")
		}
		if _, exists := d.localOutlets[*spec.FromRawID]; exists {
			return nil, fmt.Errorf("runoff: duplicate local drainage outlet at %d", *spec.FromRawID)
		}
		d.localOutlets[*spec.FromRawID] = spec
	}
	file, err := openDrainageFile(dir, "routes.csv")
	if err != nil {
		return nil, fmt.Errorf("runoff: read drainage routes: %w", err)
	}
	defer file.Close()
	digest := sha256.New()
	csv := csv.NewReader(io.TeeReader(file, digest))
	csv.ReuseRecord = true
	fields := []string{"raw_id", "kind", "next_raw_id", "terminal_raw_id", "wet_raw_id", "destination_id", "evidence_id", "basis"}
	csv.FieldsPerRecord = len(fields)
	if header, err := csv.Read(); err != nil || !slices.Equal(header, fields) {
		return nil, fmt.Errorf("runoff: invalid drainage routes header")
	}
	destinationIndex := map[string]int32{"": 0}
	for i, node := range graph.Nodes {
		point, err := drainagePoint(graph, i)
		if err != nil {
			return nil, err
		}
		fields, err := csv.Read()
		if err != nil {
			return nil, fmt.Errorf("runoff: missing or unreadable drainage route at raw point %d: %w", node.ID, err)
		}
		if bareWriter != nil && point.Surface == BareLandSurface {
			if err := bareWriter.Write(fields); err != nil {
				return nil, err
			}
		}
		raw, rawErr := strconv.ParseInt(fields[0], 10, 32)
		next, nextErr := strconv.ParseInt(fields[2], 10, 32)
		terminal, terminalErr := strconv.ParseInt(fields[3], 10, 32)
		wet, wetErr := strconv.ParseInt(fields[4], 10, 32)
		if rawErr != nil || int(raw) != node.ID || nextErr != nil || next < -1 || terminalErr != nil || terminal < 0 || wetErr != nil || wet < -1 {
			return nil, fmt.Errorf("runoff: invalid drainage raw identities at point %d", node.ID)
		}
		kind := slices.Index(drainageKinds[1:], DrainageKind(fields[1])) + 1
		if kind == 0 || (kind == int(drainageUnknown) && fields[5] != "") || (kind != int(drainageUnknown) && !drainageName(fields[5])) {
			return nil, fmt.Errorf("runoff: invalid drainage destination at point %d", node.ID)
		}
		evidence, exists := evidenceIndex[fields[6]]
		if !exists || (fields[7] != "source" && fields[7] != "inferred") {
			return nil, fmt.Errorf("runoff: route at point %d has no declared source or inference", node.ID)
		}
		if redirect != nil {
			if err := redirect.checkRow(point, fields, uint8(kind), manifest.Evidence[evidence]); err != nil {
				return nil, err
			}
		}
		destination, exists := destinationIndex[fields[5]]
		if !exists {
			destination = int32(len(d.destinations))
			destinationIndex[fields[5]] = destination
			d.destinations = append(d.destinations, fields[5])
		}
		d.position[node.ID] = int32(i + 1)
		d.entries[i] = drainageEntry{next: int32(next), terminal: int32(terminal), wet: int32(wet),
			destination: destination, evidence: evidence, kind: uint8(kind), surface: point.Surface, source: fields[7] == "source",
			originalTerminal: node.Next == nil && node.Exit == nil && node.CapacityKg == nil}
	}
	if _, err := csv.Read(); err != io.EOF {
		return nil, fmt.Errorf("runoff: drainage routes must cover exactly the ordered source terrain")
	}
	if hex.EncodeToString(digest.Sum(nil)) != manifest.RoutesSHA256 {
		return nil, fmt.Errorf("runoff: drainage routes do not match the manifest SHA-256")
	}
	if bareWriter != nil {
		bareWriter.Flush()
		if bareWriter.Error() != nil || hex.EncodeToString(bareHash.Sum(nil)) != baseline.BareRoutesSHA256 {
			return nil, fmt.Errorf("runoff: ice routes also changed the predecessor's bare paths")
		}
	}
	if redirect != nil {
		if err := redirect.finish(); err != nil {
			return nil, err
		}
		d.iceRedirect = redirect.domains
	}
	return d, nil
}

func validDrainageEvidenceRole(role string, ice, redirect bool) bool {
	switch role {
	case "terrain", "hydrography", "lgm_strait":
		return true
	case "ice_surface":
		return ice
	case "ice_redirect":
		return redirect
	}
	return false
}

func drainageDigest(value string) bool {
	if len(value) != sha256.Size*2 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func drainageName(value string) bool {
	return value != "" && value == strings.TrimSpace(value) && !strings.ContainsAny(value, "\r\n\x00")
}
