package grid

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
)

const bandCount = 36

var monthDays = [12]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

type bandSpan struct {
	start, end int
	area       int64
}

type temperatureSum struct {
	sim, reference    amount
	absolute, squared amount
	maxAbs            int64
	maxDay, maxCell   int
}

type bandYear struct {
	months [12][bandCount]temperatureSum
	days   [12]int
}

// Bands compares daily simulated air temperature with the corresponding
// input month's unmodified tas climatology, not with simulated forcing
// after interpolation or local adjustments. Each sample represents its
// full cell and one day. The 36 bands go from the South to the North Pole.
type Bands struct {
	area      []int64
	cols      int
	spans     [bandCount]bandSpan
	current   bandYear
	complete  []bandYear
	lastMonth int
	totalDays int
}

func NewBands(layout model.Grid) (*Bands, error) {
	if !validShape(layout) || layout.Rows%bandCount != 0 {
		return nil, fmt.Errorf("temperature bands require complete rows divisible into %d bands", bandCount)
	}
	bands := &Bands{area: make([]int64, len(layout.Cells)), cols: layout.Cols}
	cellsPerBand := len(layout.Cells) / bandCount
	for band := range bands.spans {
		span := &bands.spans[band]
		span.start, span.end = band*cellsPerBand, (band+1)*cellsPerBand
		for index := span.start; index < span.end; index++ {
			area := layout.Cells[index].AreaM2
			if area <= 0 || area > math.MaxInt64-span.area {
				return nil, fmt.Errorf("temperature band %d: invalid area at cell %d", band, index)
			}
			bands.area[index] = area
			span.area += area
		}
	}
	return bands, nil
}

// Add records the day-end air temperatures for one day in a zero-based
// calendar month. Each slice must be complete and match model.Grid order.
func (bands *Bands) Add(month int, modelAir, refTAS []int32) error {
	if month < 0 || month >= len(monthDays) {
		return fmt.Errorf("temperature bands: invalid zero-based month %d", month)
	}
	if len(modelAir) != len(bands.area) || len(refTAS) != len(bands.area) {
		return fmt.Errorf("temperature bands: simulated and reference samples must have %d cells", len(bands.area))
	}
	newYear := bands.totalDays > 0 && bands.lastMonth == 11 && month == 0
	if bands.totalDays > 0 && month < bands.lastMonth && !newYear {
		return fmt.Errorf("temperature bands: month %d follows month %d without a year boundary", month+1, bands.lastMonth+1)
	}
	if !newYear && bands.current.days[month] >= monthDays[month] {
		return fmt.Errorf("temperature bands: month %d already has %d days", month+1, monthDays[month])
	}
	if newYear {
		bands.complete = append(bands.complete, bands.current)
		bands.current = bandYear{}
	}

	day := bands.totalDays + 1
	for band, span := range bands.spans {
		sum := &bands.current.months[month][band]
		for index := span.start; index < span.end; index++ {
			area := bands.area[index]
			sim, reference := int64(modelAir[index]), int64(refTAS[index])
			sum.sim = sum.sim.add(product(sim, area))
			sum.reference = sum.reference.add(product(reference, area))
			absolute := max(sim-reference, reference-sim)
			square := uint64(absolute) * uint64(absolute)
			sum.absolute = sum.absolute.add(product(absolute, area))
			sum.squared = sum.squared.add(positiveProduct(square, uint64(area)))
			if sum.maxDay == 0 || absolute > sum.maxAbs {
				sum.maxAbs, sum.maxDay, sum.maxCell = absolute, day, index
			}
		}
	}
	bands.current.days[month]++
	bands.lastMonth = month
	bands.totalDays = day
	return nil
}

// Report returns each year's sampled months (Month is 1–12), followed by
// that year's summary (Month is 0). Days shows actual coverage; a
// December-to-January transition never mixes the two years' sample sums.
func (bands *Bands) Report() []model.Band {
	var report []model.Band
	for year := range bands.complete {
		report = bands.reportYear(report, year+1, &bands.complete[year])
	}
	return bands.reportYear(report, len(bands.complete)+1, &bands.current)
}

func (bands *Bands) reportYear(report []model.Band, yearNumber int, samples *bandYear) []model.Band {
	var annual [bandCount]temperatureSum
	yearDays := 0
	for month, days := range samples.days {
		if days == 0 {
			continue
		}
		yearDays += days
		for band, sum := range samples.months[month] {
			report = append(report, bands.row(band, yearNumber, month+1, days, sum))
			year := &annual[band]
			year.sim = year.sim.add(sum.sim)
			year.reference = year.reference.add(sum.reference)
			year.absolute = year.absolute.add(sum.absolute)
			year.squared = year.squared.add(sum.squared)
			if year.maxDay == 0 || sum.maxAbs > year.maxAbs ||
				sum.maxAbs == year.maxAbs && sum.maxDay < year.maxDay {
				year.maxAbs, year.maxDay, year.maxCell = sum.maxAbs, sum.maxDay, sum.maxCell
			}
		}
	}
	if yearDays != 0 {
		for band, sum := range annual {
			report = append(report, bands.row(band, yearNumber, 0, yearDays, sum))
		}
	}
	return report
}

func (bands *Bands) row(band, year, month, days int, sum temperatureSum) model.Band {
	area := bands.spans[band].area
	weight := float64(area) * float64(days)
	south := int32(-90000 + 5000*band)
	return model.Band{
		SouthMilliDeg: south,
		NorthMilliDeg: south + 5000,
		Year:          year,
		Month:         month,
		Days:          days,
		AreaM2:        area,
		SimAirMK:      sum.sim.asFloat64() / weight,
		InputAirMK:    sum.reference.asFloat64() / weight,
		BiasMK:        sum.sim.sub(sum.reference).asFloat64() / weight,
		MAEMK:         sum.absolute.asFloat64() / weight,
		RMSEMK:        math.Sqrt(sum.squared.asFloat64() / weight),
		MaxAbsErrorMK: float64(sum.maxAbs),
		MaxDay:        sum.maxDay,
		MaxRow:        sum.maxCell / bands.cols,
		MaxCol:        sum.maxCell % bands.cols,
	}
}

func validShape(layout model.Grid) bool {
	return layout.Rows > 0 && layout.Cols > 0 &&
		len(layout.Cells)%layout.Cols == 0 && len(layout.Cells)/layout.Cols == layout.Rows
}
