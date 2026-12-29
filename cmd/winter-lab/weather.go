package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"unicode/utf8"
)

const weatherLimit = 64 << 10

// Only the two daily forcings that the authored laws use are accepted.
// The calendar is relative to this run, never a geographic data source.
type Weather struct {
	Day             int `json:"day"`
	AirMK           int `json:"air_millikelvin"`
	SnowMicrometres int `json:"snow_water_micrometres"`
}

func (w Weather) celsius() float64         { return float64(w.AirMK-273150) / 1000 }
func (w Weather) snowMillimetres() float64 { return float64(w.SnowMicrometres) / 1000 }

type weatherInput struct {
	Schema int       `json:"schema"`
	Rules  int       `json:"rules"`
	Days   []Weather `json:"days"`
}

func readWeather(path string) (weatherInput, error) {
	in, err := os.Open(path)
	if err != nil {
		return weatherInput{}, err
	}
	defer in.Close()
	raw, err := io.ReadAll(io.LimitReader(in, weatherLimit+1))
	if err != nil {
		return weatherInput{}, err
	}
	return parseWeather(raw)
}

func parseWeather(raw []byte) (weatherInput, error) {
	if len(raw) > weatherLimit {
		return weatherInput{}, errors.New("weather exceeds 64 KiB")
	}
	var wire struct {
		Schema int `json:"schema"`
		Rules  int `json:"rules"`
		Days   []struct {
			Day             int  `json:"day"`
			AirMK           int  `json:"air_millikelvin"`
			SnowMicrometres *int `json:"snow_water_micrometres"`
		} `json:"days"`
	}
	if err := strictNative(raw, &wire); err != nil {
		return weatherInput{}, err
	}
	if wire.Schema != 1 || (wire.Rules != 1 && wire.Rules != 2) {
		return weatherInput{}, errors.New("weather needs schema 1 and rules 1 or 2")
	}
	if len(wire.Days) < 1 || len(wire.Days) > 90 {
		return weatherInput{}, errors.New("weather must supply 1 through 90 consecutive days")
	}
	weather := weatherInput{Schema: wire.Schema, Rules: wire.Rules, Days: make([]Weather, 0, len(wire.Days))}
	for i, d := range wire.Days {
		day := i + 1
		if d.Day != day {
			return weatherInput{}, fmt.Errorf("weather row %d must have day %d, got %d", day, day, d.Day)
		}
		if d.AirMK <= 0 || d.AirMK > math.MaxInt32 || (wire.Rules == 1 && d.AirMK%10 != 0) {
			return weatherInput{}, fmt.Errorf("day %d: air_millikelvin must be a positive 32-bit integer (a multiple of ten for rules 1)", day)
		}
		if d.SnowMicrometres == nil || *d.SnowMicrometres < 0 || *d.SnowMicrometres > math.MaxInt32 {
			return weatherInput{}, fmt.Errorf("day %d: snow_water_micrometres must be a nonnegative 32-bit integer", day)
		}
		weather.Days = append(weather.Days, Weather{Day: day, AirMK: d.AirMK, SnowMicrometres: *d.SnowMicrometres})
	}
	return weather, nil
}

// encoding/json's struct decoder otherwise accepts folded and duplicate field
// names and silently ignores null in scalar fields.
func strictNative(raw []byte, value any) error {
	if !utf8.Valid(raw) {
		return errors.New("input must be UTF-8")
	}
	tokens := json.NewDecoder(bytes.NewReader(raw))
	tokens.UseNumber()
	if err := checkJSONValue(tokens, 0); err != nil {
		return err
	}
	reader := json.NewDecoder(bytes.NewReader(raw))
	reader.DisallowUnknownFields()
	if err := reader.Decode(value); err != nil {
		return err
	}
	if err := reader.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("extra JSON after value")
	}
	return nil
}

func checkJSONValue(tokens *json.Decoder, depth int) error {
	if depth > 32 {
		return errors.New("input exceeds 32 levels of JSON nesting")
	}
	token, err := tokens.Token()
	if err != nil {
		return err
	}
	switch token {
	case nil:
		return errors.New("null is not allowed")
	case json.Delim('{'):
		seen := map[string]bool{}
		for tokens.More() {
			token, err := tokens.Token()
			if err != nil {
				return err
			}
			key := token.(string) // A JSON object key is always a string token.
			for _, letter := range key {
				if (letter < 'a' || letter > 'z') && (letter < '0' || letter > '9') && letter != '_' {
					return fmt.Errorf("field %q is not a lowercase schema name", key)
				}
			}
			if seen[key] {
				return fmt.Errorf("duplicate field %q", key)
			}
			seen[key] = true
			if err := checkJSONValue(tokens, depth+1); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for tokens.More() {
			if err := checkJSONValue(tokens, depth+1); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = tokens.Token()
	return err
}
