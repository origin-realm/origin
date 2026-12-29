package ocean

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

const (
	JointMaskManifestFile = "manifest.json"
	jointSchema           = "joint-mask-area/v1"
	jointOrder            = "C row-major, south to north then east"
	jointUnit             = "m2/cell"
)

var jointClasses = []string{"land_ice", "land_no_ice", "nonland_ice", "nonland_no_ice"}

type jointFieldEntry struct {
	Shape  []int  `json:"shape"`
	Type   string `json:"dtype"`
	Unit   string `json:"unit"`
	SHA256 string `json:"sha256"`
}

type jointGridLayout struct {
	Shape  []int  `json:"shape"`
	Bounds string `json:"bounds"`
}

type jointManifest struct {
	Schema  string   `json:"schema"`
	Classes []string `json:"classes"`
	Source  struct {
		SHA256 string `json:"sha256"`
		Land   string `json:"land"`
		Ice    string `json:"ice"`
	} `json:"source"`
	Inputs struct {
		HalfSHA256 string `json:"half_manifest_sha256"`
		FiveSHA256 string `json:"five_manifest_sha256"`
	} `json:"inputs"`
	Layout struct {
		Order     string          `json:"order"`
		Longitude string          `json:"longitude"`
		Units     string          `json:"units"`
		Half      jointGridLayout `json:"half"`
		Five      jointGridLayout `json:"five"`
	} `json:"layout"`
	Files map[string]jointFieldEntry `json:"files"`
}

func (in *Inputs) readJointMask(dir string) error {
	data, err := os.ReadFile(filepath.Join(dir, JointMaskManifestFile))
	if err != nil {
		return err
	}
	var m jointManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("read joint mask manifest: %w", err)
	}
	if m.Schema != jointSchema || !slices.Equal(m.Classes, jointClasses) || len(m.Files) != 2*len(jointClasses) {
		return fmt.Errorf("joint mask manifest: unsupported schema, classes, or file set")
	}
	layout := m.Layout
	if layout.Order != jointOrder || layout.Longitude != "[0,360)" || layout.Units != jointUnit ||
		!slices.Equal(layout.Half.Shape, []int{360, 720}) || layout.Half.Bounds != "lat [-90,90], lon [0,360], 0.5-degree cells" ||
		!slices.Equal(layout.Five.Shape, []int{36, 72}) || layout.Five.Bounds != "lat [-90,90], lon [0,360], 5-degree cells" {
		return fmt.Errorf("joint mask manifest: unsupported grid shape, bounds, orientation, or unit")
	}
	if hash, err := hex.DecodeString(m.Source.SHA256); err != nil || len(hash) != sha256.Size || m.Source.Land != "sftlf" || m.Source.Ice != "sftgif" {
		return fmt.Errorf("joint mask manifest: invalid source identity")
	}
	prefix, baseDigest, allowedDeltaPPM := "five_", m.Inputs.FiveSHA256, int32(1)
	if in.Grid.Rows == 360 {
		prefix, baseDigest, allowedDeltaPPM = "half_", m.Inputs.HalfSHA256, 0
	}
	if baseDigest != in.ManifestSHA256 {
		return fmt.Errorf("joint mask manifest: recorded base manifest SHA256 does not match the selected input pack")
	}

	var areas [4][]int64
	shape := []int{in.Grid.Rows, in.Grid.Cols}
	for i, class := range jointClasses {
		name := prefix + class + ".i8"
		field, ok := m.Files[name]
		if !ok {
			return fmt.Errorf("joint mask manifest: missing %s", name)
		}
		values, audit, err := readPayload(dir, fieldEntry(field), fieldSpec{name, "<i8", jointUnit, shape, 0, 510_065_000_000_000})
		if err != nil {
			return err
		}
		areas[i] = values
		in.MaskFiles = append(in.MaskFiles, name)
		in.JointFieldAudits = append(in.JointFieldAudits, audit)
	}
	for id := range in.Grid.Cells {
		c := &in.Grid.Cells[id]
		landIce, landFree, nonLandIce, openSea := areas[0][id], areas[1][id], areas[2][id], areas[3][id]
		if landIce+landFree+nonLandIce+openSea != c.AreaM2 {
			return fmt.Errorf("joint mask cell %d: four class areas do not sum to its %d m² cell area", id, c.AreaM2)
		}
		// The fine mask uses the very same nine point samples as the raw pack.
		// The coarse joint mask sums rounded m², while the raw chain averages
		// fine ppm before rounding, so up to one ppm difference is expected.
		landDelta := absMaskDelta(landIce+landFree, c.AreaM2, c.LandPPM)
		iceDelta := absMaskDelta(landIce+nonLandIce, c.AreaM2, c.IcePPM)
		if landDelta > allowedDeltaPPM || iceDelta > allowedDeltaPPM {
			return fmt.Errorf("joint mask cell %d: land and ice marginals differ from raw input by %d and %d ppm", id, landDelta, iceDelta)
		}
		in.Diagnostics.JointLandMaxDeltaPPM = max(in.Diagnostics.JointLandMaxDeltaPPM, landDelta)
		in.Diagnostics.JointIceMaxDeltaPPM = max(in.Diagnostics.JointIceMaxDeltaPPM, iceDelta)
		for i := range areas {
			in.Diagnostics.JointClassAreaM2[i] += areas[i][id]
		}
		c.JointKnown = true
		c.LandIceM2, c.LandNoIceM2, c.NonLandIceM2, c.OpenSeaM2 = landIce, landFree, nonLandIce, openSea
	}
	digest := sha256.Sum256(data)
	in.JointMaskSHA256 = hex.EncodeToString(digest[:])
	in.JointSourceSHA256 = m.Source.SHA256
	in.IcePartition = IcePartitionJoint
	return nil
}

func absMaskDelta(classArea, cellArea int64, rawPPM int32) int32 {
	delta := int32((classArea*wholePPM+cellArea/2)/cellArea) - rawPPM
	return max(delta, -delta)
}
