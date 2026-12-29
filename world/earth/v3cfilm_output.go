package earth

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/frameappend"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
)

type v3CFilmPublisher struct {
	layout v3CFilmLayout
	path   string
	writer *frameappend.Writer
}

type v3CFilmCapture struct {
	day      int
	stateSHA string
	cells    []v3CFilmCell
	err      error
}

func (p *v3CFilmPublisher) capture(receipt model.DayReceipt, result cloudc.DayResult) v3CFilmCapture {
	cells, err := p.layout.values(result)
	return v3CFilmCapture{day: receipt.Day, stateSHA: receipt.StateSHA256, cells: cells, err: err}
}

func (p *v3CFilmPublisher) openConfirmed(clock *v3CClock, archive, path string, history native.History, tail v3CFilmCapture, report func(V3CWaterPublication)) {
	p.openVerified(archive, path, history, clock.core.materials.input.Grid, clock.core.parameters.Material.InputSHA256,
		clock.parameterSHA, v3COperatorRevision, "v3-c-held", clock.genesis.StateSHA256, clock.initial.Core,
		clock.operators.Columns, tail, report)
}

func (p *v3CFilmPublisher) openVerified(archive, path string, history native.History, grid model.Grid, inputSHA,
	physicsSHA, operatorRevision, profile, compiledBirthSHA string, birth v3.State, columns []cloudc.BColumn,
	tail v3CFilmCapture, report func(V3CWaterPublication)) {
	head := len(history.Days)
	if err := p.openFile(archive, path, history, grid, inputSHA, physicsSHA, operatorRevision, profile); err != nil {
		report(V3CWaterPublication{Day: head, Film: true, Path: path, Err: err})
		return
	}
	if p.writer.NextDay() == 0 {
		ack, err := verifiedV3CFilmAck(history, 0)
		if err != nil || ack.StateSHA256 != compiledBirthSHA {
			p.fail(0, fmt.Errorf("earth film: compiled birth does not match the independently confirmed native birth"), report)
			return
		}
		cells, err := p.layout.birthFromCore(birth, columns)
		p.appendConfirmed(ack, v3CFilmCapture{day: 0, stateSHA: ack.StateSHA256, cells: cells, err: err}, report)
	}
	if p.writer == nil {
		return
	}
	if head != 0 && p.writer.NextDay() == head {
		ack, err := verifiedV3CFilmAck(history, head)
		if err != nil {
			p.fail(head, err, report)
			return
		}
		p.appendConfirmed(ack, tail, report)
	}
	if p.writer != nil && p.writer.NextDay() != head+1 {
		p.fail(p.writer.NextDay(), fmt.Errorf("earth film: previous native frame is missing; no new frame will skip the gap"), report)
	}
}

func (p *v3CFilmPublisher) appendConfirmed(ack frameappend.Ack, capture v3CFilmCapture, report func(V3CWaterPublication)) {
	if capture.err != nil {
		p.fail(ack.Day, capture.err, report)
		return
	}
	if capture.day != ack.Day || capture.stateSHA != ack.StateSHA256 {
		p.fail(ack.Day, fmt.Errorf("earth film: no raw frame of the acknowledged state"), report)
		return
	}
	if err := p.write(ack, capture.cells); err != nil {
		p.fail(ack.Day, err, report)
		return
	}
	report(V3CWaterPublication{Day: ack.Day, Film: true, Path: p.path})
}

func (p *v3CFilmPublisher) fail(day int, err error, report func(V3CWaterPublication)) {
	report(V3CWaterPublication{Day: day, Film: true, Path: p.path, Err: errors.Join(err, p.close())})
}

func (p *v3CFilmPublisher) openFile(archive, file string, history native.History, grid model.Grid,
	inputSHA, physicsSHA, operatorRevision, profile string) error {
	abs, err := filepath.Abs(file)
	if err != nil {
		return err
	}
	directory, err := v3CWaterDirectory(archive, filepath.Dir(abs))
	if err != nil {
		return err
	}
	p.path = filepath.Join(directory, filepath.Base(abs))
	geometry := make([]frameappend.Support, len(p.layout.support))
	for i, source := range p.layout.support {
		cell := grid.Cells[i]
		if !cell.JointKnown || cell.LandNoIceM2 != source.BareLandM2 || cell.LandIceM2 != source.LandSnowM2-source.BareLandM2 ||
			cell.NonLandIceM2 != source.ShelfM2 || cell.OpenSeaM2 != source.CellM2-source.LandSnowM2-source.ShelfM2 ||
			source.CertifiedSeaM2 > cell.OpenSeaM2 {
			return fmt.Errorf("earth film: source geometry does not partition cell %d", i)
		}
		certified := source.CertifiedSeaM2
		geometry[i] = frameappend.Support{AreaM2: cell.AreaM2, BareLandM2: cell.LandNoIceM2,
			GroundedIceM2: cell.LandIceM2, FixedNonLandIceM2: cell.NonLandIceM2,
			OceanM2: cell.OpenSeaM2, CertifiedOpenWaterM2: &certified}
	}
	if grid.Rows != 36 || grid.Cols != 72 {
		return fmt.Errorf("earth film: native C film requires the actual g0 grid")
	}
	header := frameappend.Header{AionID: history.AionID, WorldHash: string(history.WorldHash), RunID: string(history.RunID),
		InputSHA256: inputSHA, PhysicsSHA256: physicsSHA,
		OperatorRevision: operatorRevision, Profile: profile, Grid: "g0", Geometry: geometry,
		FieldSources: [7]string{
			"final C dry-column sensible heat at fixed dry mass and heat capacity; millikelvin",
			"native bare-land snow and grounded fixed-ice support snow; kg",
			"native snow on the fixed nonland shelf top; kg",
			"native modeled salt ice only on certified open supports; kg, not divided by geographic ocean area",
			"native living plant carbon over bare land; kg C",
			"native bare soil liquid water, excluding terrain runoff stores; kg",
			"millikelvin of the last executed liquid-skin contact in the native day on one certified open support that retains liquid after the local solve; not closing mixed-layer temperature",
		},
	}
	ref := func(day int) (frameappend.Ack, error) { return verifiedV3CFilmAck(history, day) }
	p.writer, err = frameappend.Open(p.path, header, len(history.Days), ref)
	return err
}

func verifiedV3CFilmAck(history native.History, day int) (frameappend.Ack, error) {
	if day < 0 || day > len(history.Days) || day >= len(history.Cuts) {
		return frameappend.Ack{}, fmt.Errorf("earth film: D%d does not belong to the verified native head", day)
	}
	var receipt model.DayReceipt
	if day == 0 {
		receipt = history.Initial
	} else {
		receipt = history.Days[day-1]
	}
	if receipt.Day != day {
		return frameappend.Ack{}, fmt.Errorf("earth film: verified native receipt does not identify day %d", day)
	}
	return v3CFilmAck(receipt, history.Cuts[day]), nil
}

func v3CFilmAck(receipt model.DayReceipt, anchor chronos.PrefixAnchor) frameappend.Ack {
	return frameappend.Ack{Day: receipt.Day, Position: uint64(anchor.Position), StateSHA256: receipt.StateSHA256,
		PrefixRoot:    strings.TrimPrefix(string(anchor.PrefixRoot), "sha256:"),
		PayloadDigest: strings.TrimPrefix(string(anchor.PayloadDigest), "sha256:")}
}

func (p *v3CFilmPublisher) write(ack frameappend.Ack, raw []v3CFilmCell) error {
	if len(raw) != len(p.layout.support) {
		return fmt.Errorf("earth film: D%d is missing its complete observed cells", ack.Day)
	}
	cells := make([]frameappend.Cell, len(raw))
	for i, src := range raw {
		area := p.layout.support[i]
		cell := frameappend.Cell{AirMK: src.AirMK, Present: frameappend.Air}
		if area.LandSnowM2 != 0 {
			cell.LandSnowKg = src.LandSnowKg
			cell.Present |= frameappend.LandSnow
		}
		if area.ShelfM2 != 0 {
			cell.FixedIceSnowKg = src.FixedIceSnowKg
			cell.Present |= frameappend.FixedIceSnow
		}
		if area.CertifiedSeaM2 != 0 {
			cell.SeaIceKg = src.SeaIceKg
			cell.Present |= frameappend.SeaIce
		}
		if area.BareLandM2 != 0 {
			cell.LivePlantKgC, cell.LandWaterKg = src.LivePlantKgC, src.LandWaterKg
			cell.Present |= frameappend.LivePlant | frameappend.LandWater
		}
		if src.SeaSurfaceMK != nil {
			cell.SeaSurfaceMK = *src.SeaSurfaceMK
			cell.Present |= frameappend.SeaSurface
		}
		cells[i] = cell
	}
	_, err := p.writer.Append(ack, cells)
	return err
}

func (p *v3CFilmPublisher) close() error {
	if p.writer == nil {
		return nil
	}
	w := p.writer
	p.writer = nil
	return w.Close()
}
