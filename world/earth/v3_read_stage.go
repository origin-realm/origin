package earth

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/world/earth/heat/profile"
	"github.com/origin-realm/origin/world/earth/model"
)

// writeV3AReadRecords emits bounded JSONL records; it does not assert a seal.
// The trusted caller writes the index after a native ACK or complete Verify.
func writeV3AReadRecords(w io.Writer, f V3AReadFrame) error {
	knownFamily := f.Schema == "soliii.globe.v3-a.read-frame/1" || f.Schema == "soliii.globe.v3-b.read-frame/1"
	if !knownFamily || int64(f.Receipt.Day) != f.SampleDay ||
		f.ClockSeconds != int64(f.Receipt.Day)*model.SecondsPerDay || (f.Receipt.Day == 0) != (f.Interval == nil) {
		return errors.New("earth V3-A read: observation is not one complete native day shape")
	}
	cells, err := f.RenderCells()
	if err != nil {
		return err
	}
	if f.Interval != nil && len(f.Interval.ArchivedForcing) != len(cells) {
		return errors.New("earth V3-A read: incomplete archived forcing of the staged day")
	}
	enc := json.NewEncoder(w)
	header := struct {
		Kind, Schema, AionID, StateSHA256                                                                          string
		WorldHash                                                                                                  spec.Hash
		Run                                                                                                        spec.RunID
		Anchor                                                                                                     chronos.PrefixAnchor
		Receipt                                                                                                    model.DayReceipt
		PreviousStateSHA256                                                                                        string
		Day                                                                                                        int
		ClockSeconds                                                                                               int64
		Coordinates                                                                                                Coordinates
		Calendar                                                                                                   Calendar
		Source                                                                                                     Source
		Climate                                                                                                    profile.Config
		OrbitAtDayCenter                                                                                           *profile.SolarPosition
		InputSHA256, PhysicsSHA256, GraphSHA256, RoutesSHA256, TerrainSHA256, RunoffSHA256, FixedIceGeometrySHA256 string
		OperatorRevision, UnknownWetPhase, BasinFillSpill, IcebergDrift, IcebergMelt                               string
		Cells, WetSupports, FixedSupports, RunoffStocks                                                            int
	}{Kind: "header", Schema: f.Schema, AionID: f.AionID, StateSHA256: f.Receipt.StateSHA256,
		WorldHash: f.WorldHash, Run: f.RunID, Anchor: f.Anchor, Receipt: f.Receipt, PreviousStateSHA256: f.PreviousStateSHA256,
		Day: f.Receipt.Day, ClockSeconds: f.ClockSeconds,
		Coordinates: f.Coordinates, Calendar: f.Calendar, Source: f.Source, Climate: f.Climate, OrbitAtDayCenter: f.OrbitAtDayCenter,
		InputSHA256: f.InputSHA256, PhysicsSHA256: f.PhysicsSHA256, GraphSHA256: f.GraphSHA256, RoutesSHA256: f.RoutesSHA256,
		TerrainSHA256: f.TerrainSHA256, RunoffSHA256: f.RunoffSHA256, FixedIceGeometrySHA256: f.FixedIceGeometrySHA256,
		OperatorRevision: f.OperatorRevision, UnknownWetPhase: f.UnknownWetPhase, BasinFillSpill: f.BasinFillSpill,
		IcebergDrift: f.IcebergDrift, IcebergMelt: f.IcebergMelt,
		Cells: len(cells), WetSupports: len(f.Wet), FixedSupports: len(f.FixedIce), RunoffStocks: len(f.Runoff)}
	if err := enc.Encode(header); err != nil {
		return err
	}
	for index, cell := range cells {
		var forcing *model.Forcing
		if f.Interval != nil {
			forcing = &f.Interval.ArchivedForcing[index]
		}
		entry := struct {
			Kind     string
			Index    int
			Geometry model.Cell
			Display  V3ARenderCell
			Dry      V3ADrySample
			Forcing  *model.Forcing
		}{"cell", index, f.Geometry[index], cell, f.Dry[index], forcing}
		if err := enc.Encode(entry); err != nil {
			return err
		}
	}
	if err := writeV3List(enc, "wet", f.Wet); err != nil {
		return err
	}
	if err := writeV3List(enc, "fixed_ice_support", f.FixedIce); err != nil {
		return err
	}
	if err := writeV3List(enc, "runoff_stock", f.Runoff); err != nil {
		return err
	}
	if f.Interval != nil {
		if err := writeV3List(enc, "wet_posting", f.Postings); err != nil {
			return err
		}
		if err := writeV3List(enc, "wet_pressure_face", f.PressureFaces); err != nil {
			return err
		}
		if err := writeV3List(enc, "wet_heat_face", f.HeatFaces); err != nil {
			return err
		}
		if err := writeV3List(enc, "air_face", f.Interval.AirFaces); err != nil {
			return err
		}
		if err := writeV3List(enc, "runoff_transfer", f.Interval.RunoffTransfers); err != nil {
			return err
		}
		if err := writeV3List(enc, "held_runoff", f.Interval.HeldRunoff); err != nil {
			return err
		}
	}
	return enc.Encode(struct {
		Kind string
		Day  int
	}{"end", f.Receipt.Day})
}

func writeV3List[T any](enc *json.Encoder, kind string, values []T) error {
	for i := range values {
		if err := enc.Encode(struct {
			Kind  string
			Value *T
		}{kind, &values[i]}); err != nil {
			return fmt.Errorf("earth V3-A read: writing %s at index %d: %w", kind, i, err)
		}
	}
	return nil
}
