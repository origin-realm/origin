package retainedcloud

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"

	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
)

// LegacyCoreSHA independently encodes the frozen held/legacy V3 state.
// No private native hash helper or producer's claimed checksum is called.
func LegacyCoreSHA(s v3.State) string { return coreSHA(s, false) }

// StableCoreSHA includes the detached phase words only under the new Simple
// scheme, leaving historical canonical words and the birth projection intact.
func StableCoreSHA(s v3.State) string { return coreSHA(s, true) }

func coreSHA(s v3.State, includeSimple bool) string {
	h := sha256.New()
	out := bufio.NewWriterSize(h, 64<<10)
	var b [8]byte
	words := func(v ...int64) {
		for _, x := range v {
			binary.LittleEndian.PutUint64(b[:], uint64(x))
			out.Write(b[:])
		}
	}
	label := func(x string) { words(int64(len(x))); out.WriteString(x) }
	for _, x := range []string{"ORIGIN-EARTH-WET-GRAPH-STATE/1", s.RunoffSHA256, s.IceSupportsSHA256, s.Wet.Scheme, s.Wet.GraphSHA256, s.Wet.RouteSHA256} {
		label(x)
	}
	words(s.Day, int64(len(s.Dry)))
	for _, d := range s.Dry {
		e, w := d.Heat, d.Water
		words(e.Air.Jm2, e.Air.RemJ, e.Land.Jm2, e.Land.RemJ, e.FixedIce.Jm2, e.FixedIce.RemJ, d.VaporKg, w.SoilLiquidKg, w.Snow.Kg, w.Snow.ColdJ.High, int64(w.Snow.ColdJ.Low), w.Carry.PrecipRem, w.Carry.SnowfallRem, w.Carry.EvapRem, d.Flora.LiveKgC, d.Flora.DetritusKgC)
	}
	words(int64(len(s.Wet.Nodes)))
	for _, p := range s.Wet.Nodes {
		c := p.Column
		words(c.LiquidKg, c.IceKg, c.LiquidSensibleJ.High, int64(c.LiquidSensibleJ.Low), c.IceSensibleJ.High, int64(c.IceSensibleJ.Low), p.FloatingSnowKg, p.FloatingSnowSensibleJ.High, int64(p.FloatingSnowSensibleJ.Low), p.IcebergKg, p.IcebergSensibleJ.High, int64(p.IcebergSensibleJ.Low))
		if includeSimple && s.Wet.Scheme == "origin.earth.wetstep/simple-float-1" {
			words(p.DetachedSnowKg, p.DetachedSnowSensibleJ.High, int64(p.DetachedSnowSensibleJ.Low), p.DetachedProvedKg, p.DetachedPatchLo, p.DetachedPatchHi)
		}
	}
	words(int64(len(s.Wet.PressureRemainderKg)))
	for _, r := range s.Wet.PressureRemainderKg {
		words(int64(math.Float64bits(r)))
	}
	words(int64(len(s.Runoff)))
	for _, p := range s.Runoff {
		words(p.Kg, p.SensibleJ.High, int64(p.SensibleJ.Low))
	}
	words(int64(len(s.Ice)))
	for _, p := range s.Ice {
		words(int64(p.SupportID), p.Day, p.Snow.Kg, p.Snow.ColdJ.High, int64(p.Snow.ColdJ.Low), p.SMB.Kg, p.SMB.ColdJ.High, int64(p.SMB.ColdJ.Low), p.OpeningSnowKg, p.PersistentSnowKg, p.SMBRem)
	}
	out.Flush()
	return hex.EncodeToString(h.Sum(nil))
}

// ColumnsSHA encodes the fixed air column words independently.
func ColumnsSHA(columns []cloudc.BColumn) string {
	h := sha256.New()
	h.Write([]byte("ORIGIN-C-COLUMNS-FROM-BOUND-B/1\x00"))
	var b [8]byte
	put := func(x uint64) { binary.LittleEndian.PutUint64(b[:], x); h.Write(b[:]) }
	put(uint64(len(columns)))
	for _, c := range columns {
		put(uint64(c.Geometry.AreaM2))
		put(math.Float64bits(c.FixedPressurePa))
		put(math.Float64bits(c.DryMassKg))
		put(math.Float64bits(c.Geometry.SurfacePressurePa))
		put(math.Float64bits(c.Geometry.SensibleCapacityJm2K))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Digest checks the lower-case SHA-256 encoding used in V3 pins.
func Digest(s string) bool {
	v, e := hex.DecodeString(s)
	return e == nil && len(v) == 32 && hex.EncodeToString(v) == s
}
