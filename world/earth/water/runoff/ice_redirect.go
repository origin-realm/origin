package runoff

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"slices"
	"strconv"
)

const iceRedirectProofFile = "ice-fed-redirect.json"
const iceRedirectDomainsFile = "ice-fed-redirect-domains.csv"

type iceFedRedirect struct {
	BaselineManifestSHA256 string `json:"baseline_manifest_sha256"`
	ProofFile              string `json:"proof_file"`
	DomainsFile            string `json:"domains_file"`
}

// IceRedirectBaseline contains independently pinned original catchments and
// the joint table's original rows outside the exact set approved for rerouting.
// These are static input identities, not parameters of the daily solver.
type IceRedirectBaseline struct {
	ManifestSHA256        string
	DomainsSHA256         string
	UnchangedRoutesSHA256 string
}

type iceRedirectRows struct {
	domains   map[int]string
	matched   int
	unchanged hash.Hash
	writer    *csv.Writer
	baseline  IceRedirectBaseline
}

// IceRedirectDomain reports original ice origin membership, not today's
// destination. Bare pond points themselves are never tagged by this rule.
func (d *DrainageTable) IceRedirectDomain(raw int) string {
	if d == nil {
		return ""
	}
	return d.iceRedirect[raw]
}

func bindIceRedirect(dir string, m drainageManifest, baseline *IceRedirectBaseline) (*iceRedirectRows, error) {
	if (m.IceFedRedirect != nil) != (baseline != nil) {
		return nil, fmt.Errorf("runoff: the original ice-catchment redirections need their own reviewed manifest")
	}
	if baseline == nil {
		return nil, nil
	}
	proof := m.IceFedRedirect
	if !drainageDigest(baseline.ManifestSHA256) || !drainageDigest(baseline.DomainsSHA256) ||
		!drainageDigest(baseline.UnchangedRoutesSHA256) || proof.BaselineManifestSHA256 != baseline.ManifestSHA256 ||
		proof.ProofFile != iceRedirectProofFile || proof.DomainsFile != iceRedirectDomainsFile ||
		!slices.ContainsFunc(m.Artifacts, func(a drainageArtifact) bool { return a.File == iceRedirectProofFile }) ||
		!slices.ContainsFunc(m.Artifacts, func(a drainageArtifact) bool {
			return a.File == iceRedirectDomainsFile && a.SHA256 == baseline.DomainsSHA256
		}) {
		return nil, fmt.Errorf("runoff: redirection does not bind the exact joint predecessor and both ice-catchment artifacts")
	}
	f, err := openDrainageFile(dir, iceRedirectDomainsFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != baseline.DomainsSHA256 {
		return nil, fmt.Errorf("runoff: original ice-catchment membership differs from its lock")
	}
	r := csv.NewReader(bytes.NewReader(data))
	if header, err := r.Read(); err != nil || !slices.Equal(header, []string{"raw_id", "old_hybas_id"}) {
		return nil, fmt.Errorf("runoff: invalid original ice-catchment membership header")
	}
	domains := make(map[int]string)
	last := -1
	for {
		fields, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		raw, err := strconv.Atoi(fields[0])
		domain := fields[1]
		if err != nil || raw <= last || (domain != "7060073760" && domain != "7060074940") {
			return nil, fmt.Errorf("runoff: invalid ordered original ice-catchment member %q", fields)
		}
		domains[raw], last = domain, raw
	}
	unchanged := sha256.New()
	return &iceRedirectRows{domains: domains, unchanged: unchanged, writer: csv.NewWriter(unchanged), baseline: *baseline}, nil
}

func (x *iceRedirectRows) checkRow(point TerrainPoint, row []string, kind uint8, evidence DrainageEvidence) error {
	domain, found := x.domains[point.ID]
	if found {
		if point.Surface != GroundedIceSurface && point.Surface != ShelfTopSurface {
			return fmt.Errorf("runoff: original ice catchment claims a non-ice point at raw %d", point.ID)
		}
		x.matched++
	}
	if evidence.Role != "ice_redirect" {
		return x.writer.Write(row)
	}
	if !found || kind != drainageExternal || row[7] != "inferred" || evidence.ID != "ice-fed-redirect-"+domain {
		return fmt.Errorf("runoff: redirection at raw %d is outside its approved ice catchment or has no certified open tail", point.ID)
	}
	return nil
}

func (x *iceRedirectRows) finish() error {
	x.writer.Flush()
	if x.matched != len(x.domains) || x.writer.Error() != nil || hex.EncodeToString(x.unchanged.Sum(nil)) != x.baseline.UnchangedRoutesSHA256 {
		return fmt.Errorf("runoff: a frozen joint route or original ice-catchment membership changed")
	}
	return nil
}
