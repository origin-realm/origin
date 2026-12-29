package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"

	"github.com/origin-realm/origin/hosts/solar/eclipse"
)

func main() {
	flags := flag.NewFlagSet("eclipse-map", flag.ExitOnError)
	date := flags.String("date", "", "UTC date of greatest eclipse (YYYY-MM-DD; required)")
	dut1 := flags.String("dut1", "", "UT1 minus UTC in seconds at 00:00 UTC on date (required)")
	dut1Next := flags.String("dut1-next", "", "UT1 minus UTC in seconds at 00:00 UTC on the next date (required)")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: eclipse-map -date YYYY-MM-DD -dut1 SECONDS -dut1-next SECONDS < sites.csv > eclipse.geojson")
		flags.PrintDefaults()
	}
	flags.Parse(os.Args[1:])
	if *date == "" || *dut1 == "" || *dut1Next == "" || flags.NArg() != 0 {
		flags.Usage()
		os.Exit(2)
	}
	if err := run(*date, *dut1, *dut1Next, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "eclipse-map:", err)
		os.Exit(1)
	}
}

func run(date, dut1Flag, dut1NextFlag string, input io.Reader, output io.Writer) error {
	dut1, err := strconv.ParseFloat(dut1Flag, 64)
	if err != nil {
		return fmt.Errorf("-dut1 must be a number of seconds: %w", err)
	}
	dut1Next, err := strconv.ParseFloat(dut1NextFlag, 64)
	if err != nil {
		return fmt.Errorf("-dut1-next must be a number of seconds: %w", err)
	}
	sites, err := readSites(input)
	if err != nil {
		return err
	}
	data, err := eclipse.PreviewGeoJSON(date, dut1, dut1Next, sites)
	if err != nil {
		return err
	}
	_, err = output.Write(data)
	if err != nil {
		return fmt.Errorf("write GeoJSON: %w", err)
	}
	return nil
}

func readSites(input io.Reader) ([]eclipse.Site, error) {
	columns := []string{"id", "name", "lat_deg", "lon_deg", "elevation_m"}
	reader := csv.NewReader(input)
	reader.FieldsPerRecord = len(columns)
	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("read site CSV header: %w", err)
	}
	if !slices.Equal(header, columns) {
		return nil, fmt.Errorf("site CSV header must be id,name,lat_deg,lon_deg,elevation_m")
	}

	var sites []eclipse.Site
	for {
		row, err := reader.Read()
		if err == io.EOF {
			return sites, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read site CSV: %w", err)
		}
		var coordinates [3]float64
		for i, field := range row[2:] {
			coordinates[i], err = strconv.ParseFloat(field, 64)
			if err != nil {
				line, _ := reader.FieldPos(i + 2)
				return nil, fmt.Errorf("site CSV line %d, %s: %w", line, columns[i+2], err)
			}
		}
		sites = append(sites, eclipse.Site{
			ID: row[0], Name: row[1], Lat: coordinates[0], Lon: coordinates[1], Elevation: coordinates[2],
		})
	}
}
