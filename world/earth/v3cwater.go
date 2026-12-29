package earth

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

type v3CPrecipitation struct {
	RainKg int64 `json:"rain_kg"`
	SnowKg int64 `json:"snow_kg"`
	DewKg  int64 `json:"dew_kg"`
}

type v3CWetRefusal struct {
	ReceiptID string `json:"receipt_id"`
	Kind      string `json:"kind"`
	Reason    string `json:"reason"`
}

type v3CWaterCell struct {
	Cell                    int                    `json:"cell"`
	AreaM2                  int64                  `json:"area_m2"`
	OpeningVaporKg          int64                  `json:"opening_vapor_kg"`
	OpeningCloudLiquidKg    int64                  `json:"opening_cloud_liquid_kg"`
	OpeningCloudIceKg       int64                  `json:"opening_cloud_ice_kg"`
	RequestedEvapKg         int64                  `json:"requested_evap_kg"`
	ActualEvapKg            int64                  `json:"actual_evap_kg"`
	NetVaporTransportKg     int64                  `json:"net_vapor_transport_kg"`
	VaporAvailableForP      int64                  `json:"vapor_available_for_precipitation_kg"`
	Requested               v3CPrecipitation       `json:"requested"`
	FundedByVapor           v3CPrecipitation       `json:"funded_by_vapor"`
	QuotedByReceivers       v3CPrecipitation       `json:"quoted_by_receivers"`
	ActuallyPaid            v3CPrecipitation       `json:"actually_paid"`
	VaporLimited            v3CPrecipitation       `json:"vapor_limited"`
	ReceiverQuoteLimited    v3CPrecipitation       `json:"receiver_quote_limited"`
	ReceiverFinalUnaccepted v3CPrecipitation       `json:"receiver_final_unaccepted"`
	WetRefusals             []v3CWetRefusal        `json:"wet_refusals,omitempty"`
	PostBCandidate          cloud.ColumnState      `json:"post_b_candidate"`
	CloudAdjustment         cloud.DiagnosticResult `json:"cloud_adjustment"`
	CloudWindowUnavailable  string                 `json:"cloud_window_unavailable,omitempty"`
	AfterAirK               float64                `json:"air_temperature_k"`
}

type v3CWaterDay struct {
	Schema           string               `json:"schema"`
	AionID           string               `json:"aion_id"`
	RunID            string               `json:"run_id"`
	WorldHash        string               `json:"world_hash"`
	InputsSHA256     string               `json:"inputs_sha256"`
	ParametersSHA256 string               `json:"physics_parameters_sha256"`
	BPhysicalD0      string               `json:"b_physical_d0_sha256"`
	CloudRecipe      string               `json:"cloud_recipe"`
	FalloutPolicy    string               `json:"fallout_policy"`
	StateSHA256      string               `json:"state_sha256"`
	CoreStateSHA256  string               `json:"b_core_candidate_sha256"`
	Day              int                  `json:"day"`
	Anchor           chronos.PrefixAnchor `json:"anchor"`
	VaporFaceCount   int                  `json:"vapor_face_count"`
	Cells            []v3CWaterCell       `json:"cells,omitempty"`
	July             []v3CJulyCell        `json:"july_selected_cells,omitempty"`
}

type V3CWaterPublication struct {
	Day     int
	Path    string
	SHA     string
	Summary bool
	Film    bool
	Err     error // the day is already committed when an observer error is reported
}

// AdvanceV3CWithWaterEvidence emits a compact optional proof for each new ACK.
// It does not replay for the observer and does not write in the world's archive.
func (r Runner) AdvanceV3CWithWaterEvidence(ctx context.Context, from, until int, directory string, report func(V3CWaterPublication)) (model.DayReceipt, error) {
	return r.advanceV3CWater(ctx, from, until, directory, false, "", report)
}

// AdvanceV3CWithMonthlyWaterEvidence publishes scalar whole-globe proof on
// each new ACK, but retains full cell evidence only at actual month ends.
func (r Runner) AdvanceV3CWithMonthlyWaterEvidence(ctx context.Context, from, until int, directory string, report func(V3CWaterPublication)) (model.DayReceipt, error) {
	return r.advanceV3CWater(ctx, from, until, directory, true, "", report)
}

func (r Runner) AdvanceV3CWithFilm(ctx context.Context, from, until int, directory, filmPath string, report func(V3CWaterPublication)) (model.DayReceipt, error) {
	return r.advanceV3CWater(ctx, from, until, directory, true, filmPath, report)
}

func (r Runner) advanceV3CWater(ctx context.Context, from, until int, directory string, monthly bool, filmPath string, report func(V3CWaterPublication)) (model.DayReceipt, error) {
	if report == nil {
		return model.DayReceipt{}, errors.New("earth V3-C read: a publication result callback is required")
	}
	clock, out, err := r.openV3C()
	if err != nil {
		return model.DayReceipt{}, err
	}
	var path string
	var pending v3CWaterDay
	var captureErr error
	var julyWet []wetstep.Support
	var film *v3CFilmPublisher
	var lastFilm v3CFilmCapture
	if filmPath != "" {
		materials := clock.core.materials
		layout, err := newV3CFilmLayout(materials.input.Grid, materials.ice.Supports, materials.topology.Nodes())
		if err != nil {
			return model.DayReceipt{}, err
		}
		film = &v3CFilmPublisher{layout: layout}
		// The necessary native open already verifies its original prefix. Only
		// the last previously committed cut is retained from that computation.
		clock.observe = func(_ cloudc.State, result cloudc.DayResult, receipt model.DayReceipt) {
			if receipt.Day == from {
				lastFilm = film.capture(receipt, result)
			}
		}
	}
	var capturedFilm v3CFilmCapture
	hooks := native.PaceHooks{
		Opened: func(history native.History) error {
			if directory != "" {
				var err error
				path, err = v3CWaterDirectory(out, directory)
				if err != nil {
					return err
				}
			}
			if film != nil {
				film.openConfirmed(clock, out, filmPath, history, lastFilm, report)
				lastFilm = v3CFilmCapture{}
			}
			clock.observe = func(before cloudc.State, result cloudc.DayResult, receipt model.DayReceipt) {
				if directory != "" {
					pending, captureErr = captureV3CWater(clock.core.materials.input.Grid, before, result, receipt)
					if captureErr == nil && calendarFor(receipt.Day).Month == 7 {
						if julyWet == nil {
							julyWet = clock.core.materials.topology.Nodes()
						}
						pending.July, captureErr = captureV3CJuly(pending.Cells, before, result, clock.core.materials.ice.Supports, julyWet)
					}
					pending.AionID, pending.RunID, pending.WorldHash = history.AionID, string(history.RunID), string(history.WorldHash)
					pending.InputsSHA256, pending.ParametersSHA256 = clock.core.parameters.Material.InputSHA256, clock.parameterSHA
				}
				if film != nil && film.writer != nil {
					capturedFilm = film.capture(receipt, result)
				}
			}
			return nil
		},
		Committed: func(receipt model.DayReceipt, anchor chronos.PrefixAnchor) error {
			if film != nil && film.writer != nil {
				film.appendConfirmed(v3CFilmAck(receipt, anchor), capturedFilm, report)
				capturedFilm = v3CFilmCapture{}
			}
			if directory == "" {
				return nil
			}
			defer func() { pending, captureErr = v3CWaterDay{}, nil }()
			if captureErr == nil && (pending.Day != receipt.Day || pending.StateSHA256 != receipt.StateSHA256) {
				captureErr = errors.New("earth V3-C read: no water trace of the committed day")
			}
			if captureErr != nil {
				report(V3CWaterPublication{Day: receipt.Day, Summary: monthly, Err: captureErr})
				return nil
			}
			pending.Anchor = anchor
			if monthly {
				report(writeV3CWaterSummary(path, pending, receipt.Budget))
				if !v3CMonthEnd(receipt.Day) {
					return nil
				}
			}
			publication := V3CWaterPublication{Day: receipt.Day}
			stem := fmt.Sprintf("day-%09d-water-", receipt.Day)
			publication.Path, publication.SHA, publication.Err = writeV3Immutable(path, stem, ".json.gz", func(w io.Writer) error {
				compressed := gzip.NewWriter(w)
				encodeErr := json.NewEncoder(compressed).Encode(pending)
				return errors.Join(encodeErr, compressed.Close())
			})
			if publication.Path != "" {
				publication.Path = filepath.Join(path, publication.Path)
			}
			report(publication)
			return nil
		},
	}
	defer func() { clock.observe = nil }()
	receipt, err := clock.native(out).Pace(ctx, from, until, time.Nanosecond, hooks)
	if film != nil {
		if closeErr := film.close(); closeErr != nil {
			report(V3CWaterPublication{Day: receipt.Day, Film: true, Path: film.path, Err: closeErr})
		}
	}
	return receipt, err
}

func v3CWaterDirectory(archive, directory string) (string, error) {
	if directory == "" {
		return "", errors.New("earth V3-C read: a separate evidence directory is required")
	}
	root, err := filepath.EvalSymlinks(archive)
	if err != nil {
		return "", err
	}
	path, err := filepath.Abs(directory)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	newDir := errors.Is(err, os.ErrNotExist)
	if newDir {
		parent, parentErr := filepath.EvalSymlinks(filepath.Dir(path))
		if parentErr != nil {
			return "", parentErr
		}
		resolved = filepath.Join(parent, filepath.Base(path))
	} else if err != nil {
		return "", err
	}
	if relative, err := filepath.Rel(root, resolved); err == nil && filepath.IsLocal(relative) {
		return "", errors.New("earth V3-C read: evidence directory is inside the native archive")
	}
	if newDir {
		return resolved, os.Mkdir(resolved, 0700)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("earth V3-C read: evidence location is not a directory")
	}
	return resolved, nil
}

func captureV3CWater(grid model.Grid, before cloudc.State, result cloudc.DayResult, receipt model.DayReceipt) (v3CWaterDay, error) {
	core := result.Trace.CoreResult.Trace
	day := v3CWaterDay{Schema: "soliii.globe.v3-c-held.water-day/1", Day: receipt.Day, StateSHA256: receipt.StateSHA256,
		CoreStateSHA256: result.Trace.CoreStateSHA256, BPhysicalD0: before.Identity.BPhysicalD0SHA256,
		CloudRecipe: before.Identity.CloudRecipeID, FalloutPolicy: before.Identity.FalloutPolicyID,
		VaporFaceCount: len(core.Air.Faces), Cells: make([]v3CWaterCell, len(grid.Cells))}
	refused := make(map[string]v3CWetRefusal)
	for _, posting := range core.Wet.Postings {
		if !posting.Accepted {
			refused[posting.ReceiptID] = v3CWetRefusal{posting.ReceiptID, string(posting.Kind), posting.Reason}
		}
	}
	for i, cell := range grid.Cells {
		opening := before.Core.Dry[i].VaporKg
		afterE := core.Prepared.Dry[i].VaporKg // credited from actual, approved local E before transport
		available := core.Air.VaporKg[i]
		demand := core.Prepared.Requests[i].Requested
		plan := core.Plan.Condensation[i]
		settled := core.FinalDry.Condensation[i]
		adjustment := result.Trace.Cells[i]
		requested := v3CPrecipitation{demand.RainKg, demand.SnowKg, demand.DewKg}
		funded := v3CPrecipitationSum(plan.Offers)
		quoted := v3CPrecipitationSum(plan.ConfirmedLocal)
		var wetRefusals []v3CWetRefusal
		for _, wet := range plan.WetDeposits {
			quoted.RainKg += wet.Paid.RainKg
			quoted.SnowKg += wet.Paid.SnowKg
			quoted.DewKg += wet.Paid.DewKg
			for _, id := range wet.ReceiptIDs {
				if refusal, rejected := refused[id]; rejected {
					wetRefusals = append(wetRefusals, refusal)
				}
			}
		}
		paid := v3CPrecipitation{settled.Paid.RainKg, settled.Paid.SnowKg, settled.Paid.DewKg}
		vaporLimit := requested.minus(funded)
		receiverLimit := funded.minus(quoted)
		unaccepted := quoted.minus(paid)
		if afterE < opening || afterE-opening > demand.EvapKg || vaporLimit.negative() || receiverLimit.negative() || unaccepted.negative() ||
			available-paid.RainKg-paid.SnowKg-paid.DewKg != adjustment.Before.VaporKg {
			return v3CWaterDay{}, fmt.Errorf("earth V3-C read: paid weather limits do not close for cell %d", i)
		}
		day.Cells[i] = v3CWaterCell{Cell: i, AreaM2: cell.AreaM2, OpeningVaporKg: opening,
			OpeningCloudLiquidKg: before.Clouds[i].LiquidKg, OpeningCloudIceKg: before.Clouds[i].IceKg,
			RequestedEvapKg: demand.EvapKg, ActualEvapKg: afterE - opening,
			NetVaporTransportKg: available - afterE, VaporAvailableForP: available,
			Requested: requested, FundedByVapor: funded, QuotedByReceivers: quoted, ActuallyPaid: paid,
			VaporLimited: vaporLimit, ReceiverQuoteLimited: receiverLimit, ReceiverFinalUnaccepted: unaccepted,
			WetRefusals:    wetRefusals,
			PostBCandidate: adjustment.Before, CloudAdjustment: adjustment.Final, CloudWindowUnavailable: adjustment.WindowWitness.UnavailableReason,
			AfterAirK: adjustment.AfterAirK}
	}
	return day, nil
}

func v3CPrecipitationSum(sites []water.WaterV3SiteDemand) v3CPrecipitation {
	var total v3CPrecipitation
	for _, site := range sites {
		total.RainKg += site.Requested.RainKg
		total.SnowKg += site.Requested.SnowKg
		total.DewKg += site.Requested.DewKg
	}
	return total
}

func (m v3CPrecipitation) minus(other v3CPrecipitation) v3CPrecipitation {
	return v3CPrecipitation{m.RainKg - other.RainKg, m.SnowKg - other.SnowKg, m.DewKg - other.DewKg}
}

func (m v3CPrecipitation) negative() bool {
	return m.RainKg < 0 || m.SnowKg < 0 || m.DewKg < 0
}
