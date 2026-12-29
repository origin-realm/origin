package entry

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// ForecastOriginal is the explicit local CLI view of settled forecast
// originals. It does not add fields or operations to shared requests.
func (e Engine) ForecastOriginal(ctx context.Context, op string, r Request, emit Emit) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, installed := e.worldFactories(); !installed || e.LocalTaskRuleID != "" || e.LocalWinterRuleID != "" ||
		len(e.WorldDirs) != 0 || e.Residences.Identity() != "" || e.sharedWork != nil {
		return bad("A forecast original can be read only from an installed world in a full local library you explicitly select")
	}
	if !filepath.IsAbs(e.Root) || strings.HasPrefix(filepath.ToSlash(e.Root), "//") ||
		!valid(r.World) || (op != "list" && (op != "show" || !valid(r.History))) {
		return bad("To read a forecast original, explicitly select the absolute path to the local history library and a world; inspect requires an explicitly selected visible history name")
	}
	e.Root = filepath.Clean(e.Root)
	root, err := os.Lstat(e.Root)
	if err != nil {
		return err
	}
	if !root.IsDir() {
		return bad("A forecast original must be read from an explicitly selected ordinary local history library")
	}
	if op == "list" {
		return e.Do(ctx, op, r, func(row Row) error {
			for _, world := range row["worlds"].([]Row) {
				for _, history := range world["histories"].([]Row) {
					if history["step"] == nil {
						continue
					}
					// Probe only the exact name already in the ordinary
					// catalogue. Do not enumerate or read any case files.
					dir, err := e.forecastFolder(r.World, history["name"].(string))
					if err != nil {
						continue
					}
					if info, err := os.Lstat(filepath.Join(dir, "settlement.json")); err == nil && info.Mode().IsRegular() {
						history["forecast_original"] = "unverified"
					}
				}
			}
			return emit(row)
		})
	}

	program, err := e.selectProgram(r.World)
	if err != nil {
		return err
	}
	w := program.world
	e = e.withSession(w.ID, program.newReader())
	p, result, err := e.readForecast(w, r.History)
	if err != nil {
		return err
	}
	r.History = "" // Here --history selects the case, not its original source.
	if err := p.bindVerification(r); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Readback has the same visibility boundary as ordinary history. The
	// case files cannot turn a private native intervention into a public arm.
	for _, operation := range []json.RawMessage{p.Change, p.Against} {
		if !historicalPublicForkPayload(operation) || reservedGenesisFork(w, p.Goal.At, operation) {
			return bad("Both forecast arms must record public, ordinary branch changes")
		}
	}

	metricName := p.Goal.Metric
	for _, quantity := range w.Quantities() {
		if quantity.Key == p.Goal.Metric {
			metricName = quantity.Name
			break
		}
	}
	return emit(Row{
		"v": 1, "ok": true, "type": "forecast_original", "world": w.ID, "history": p.Name, "verified": true,
		"forecast": Row{
			"goal": Row{"metric": p.Goal.Metric, "name": metricName, "unit": p.Goal.Unit, "direction": p.Goal.Direction,
				"at": p.Goal.At, "to": p.Goal.To},
			"source": p.Source, "source_cut": p.SourceCut, "source_value": p.Before, "plan_digest": result.Plan,
			"selected": result.Selected, "outcome": result.Outcome,
			"change":  Row{"operation": p.Change, "end": result.Change.End, "end_value": result.Change.EndValue},
			"against": Row{"operation": p.Against, "end": result.Against.End, "end_value": result.Against.EndValue},
			"borrow_preview": Row{
				"at": p.Goal.At, "to": p.Goal.To, "change": p.Change,
				"forecast": Row{"against": p.Against, "metric": p.Goal.Metric, "direction": p.Goal.Direction,
					"learn_from": []string{p.Name}, "borrow_preview": true},
			},
			"meaning": "The two arms came from the same old source, so this is one case. The old case's measured outcome is not the current outcome and says nothing about causation or who regrets what.",
			"next":    "For a read-only preview in the same world, use branch with --history set to a history with a different starting state, currently stopped at the listed at, and --name set to a new child history name. Pass the listed at, to, and change as --at, --to, and --change, respectively; pass only the inner forecast object as --forecast, and keep borrow_preview:true. Do not reuse the old prior; the preview does not write a forecast.",
		},
	})
}
