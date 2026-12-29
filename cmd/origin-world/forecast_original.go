package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const forecastOriginalListUsage = "Want to see what else was tried at the time? With full local-library read access, ls --forecast-original --root <absolute path to an existing history library> --world <installed world> only flags same-named, unverified records for visible histories."
const forecastOriginalShowUsage = "With full local-library read access, inspect --forecast-original --root <absolute path to an existing history library> --world <installed world> --history <visible history name> checks one case's two approaches and outcome, not the current answer; use --at / --to to limit the old window, or add --json to read both arms and read-only preview parameters."
const forecastOriginalUsage = "Local forecast original: " + forecastOriginalListUsage + "\n" + forecastOriginalShowUsage

func localForecastOriginal(ctx context.Context, cmd entry.Command, root string, seen selectedFlags, fields map[string]json.RawMessage, emit entry.Emit) error {
	allowed := []string{"forecast-original", "root", "world", "json"}
	if cmd.Name == "show" {
		allowed = append(allowed, "history", "at", "to")
	}
	if !seen["root"] || !seen["world"] || !seen.only(allowed...) || (cmd.Name == "show" && !seen["history"]) {
		return entry.Invalid(forecastOriginalUsage)
	}
	r, err := decodeWorldCLIRequest(cmd, fields)
	if err != nil {
		return err
	}
	return installedWorldEngine(root, entry.Residences{}).ForecastOriginal(ctx, cmd.Name, r, emit)
}

func plainForecastOriginal(row entry.Row) string {
	f := row["forecast"].(entry.Row)
	goal := f["goal"].(entry.Row)
	direction := "Higher is better"
	if goal["direction"] == "min" {
		direction = "Lower is better"
	}
	lines := []string{fmt.Sprintf("Forecast original for %s/%s verified: %s (%s, %s), comparing from after step %d through step %d; starting value for source history %s was %v.",
		row["world"], row["history"], goal["name"], goal["unit"], direction, goal["at"], goal["to"], f["source"], f["source_value"])}
	for _, arm := range []string{"change", "against"} {
		label := "Not selected at the time"
		if f["selected"] == arm {
			label = "Selected at the time"
		}
		option := f[arm].(entry.Row)
		lines = append(lines, fmt.Sprintf("%s (%s): %s; final value %v; final anchor %s.",
			arm, label, compact(option["operation"]), option["end_value"], compact(option["end"])))
	}
	outcome := "Tie"
	if f["outcome"] != "tie" {
		outcome = fmt.Sprint(f["outcome"], " wins")
	}
	lines = append(lines, fmt.Sprintf("Past case result: %s. Source anchor %s; original plan digest %s.", outcome, compact(f["source_cut"]), f["plan_digest"]),
		fmt.Sprint(f["meaning"]), fmt.Sprint(f["next"]), compact(f["borrow_preview"]))
	return strings.Join(lines, "\n")
}
