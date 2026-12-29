package earth

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
)

// V3 uses a separate state domain. Counts and explicit word order keep a
// graph node, terrain bank or ice support from being mistaken for a dry cell.
// The full state stays outside the native receipt; it records this digest.
func hashV3State(state v3.State) string {
	digest := sha256.New()
	out := bufio.NewWriterSize(digest, 64<<10)
	w := v3StateWriter{target: out}
	w.label("ORIGIN-EARTH-WET-GRAPH-STATE/1")
	w.label(state.RunoffSHA256)
	w.label(state.IceSupportsSHA256)
	w.label(state.Wet.Scheme)
	w.label(state.Wet.GraphSHA256)
	w.label(state.Wet.RouteSHA256)

	w.words(state.Day, int64(len(state.Dry)))
	for _, c := range state.Dry {
		h, b := c.Heat, c.Water
		w.words(h.Air.Jm2, h.Air.RemJ, h.Land.Jm2, h.Land.RemJ, h.FixedIce.Jm2, h.FixedIce.RemJ,
			c.VaporKg, b.SoilLiquidKg, b.Snow.Kg, b.Snow.ColdJ.High, int64(b.Snow.ColdJ.Low),
			b.Carry.PrecipRem, b.Carry.SnowfallRem, b.Carry.EvapRem, c.Flora.LiveKgC, c.Flora.DetritusKgC)
	}
	w.words(int64(len(state.Wet.Nodes)))
	for _, n := range state.Wet.Nodes {
		c := n.Column
		w.words(c.LiquidKg, c.IceKg, c.LiquidSensibleJ.High, int64(c.LiquidSensibleJ.Low), c.IceSensibleJ.High, int64(c.IceSensibleJ.Low),
			n.FloatingSnowKg, n.FloatingSnowSensibleJ.High, int64(n.FloatingSnowSensibleJ.Low),
			n.IcebergKg, n.IcebergSensibleJ.High, int64(n.IcebergSensibleJ.Low))
		if state.Wet.Scheme == wetstep.SimpleStateScheme {
			w.words(n.DetachedSnowKg, n.DetachedSnowSensibleJ.High, int64(n.DetachedSnowSensibleJ.Low),
				n.DetachedProvedKg, n.DetachedPatchLo, n.DetachedPatchHi)
		}
	}
	w.words(int64(len(state.Wet.PressureRemainderKg)))
	for _, remainder := range state.Wet.PressureRemainderKg {
		w.words(int64(math.Float64bits(remainder)))
	}
	w.words(int64(len(state.Runoff)))
	for _, n := range state.Runoff {
		w.words(n.Kg, n.SensibleJ.High, int64(n.SensibleJ.Low))
	}
	w.words(int64(len(state.Ice)))
	for _, n := range state.Ice {
		w.words(int64(n.SupportID), n.Day, n.Snow.Kg, n.Snow.ColdJ.High, int64(n.Snow.ColdJ.Low),
			n.SMB.Kg, n.SMB.ColdJ.High, int64(n.SMB.ColdJ.Low), n.OpeningSnowKg, n.PersistentSnowKg, n.SMBRem)
	}
	// Every write targets sha256 through a buffer; neither can fail.
	out.Flush()
	return hex.EncodeToString(digest.Sum(nil))
}

type v3StateWriter struct {
	target *bufio.Writer
	buffer [128]byte
}

func (w *v3StateWriter) label(value string) {
	w.words(int64(len(value)))
	w.target.WriteString(value)
}

func (w *v3StateWriter) words(values ...int64) {
	for i, value := range values {
		binary.LittleEndian.PutUint64(w.buffer[i*8:], uint64(value))
	}
	w.target.Write(w.buffer[:8*len(values)])
}
