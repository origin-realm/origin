package water

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

// IceSupportParcel is freshwater solid mass and signed sensible cold content
// relative to 273.15 K. Its full enthalpy is ColdJ - kg*Lf. Other phases may
// not use ColdJ independently of the corresponding material transfer.
type IceSupportParcel struct {
	Kg    int64
	ColdJ model.WideJ
}

type IceSupportStockV3 struct {
	SupportID                       int
	Day                             int64
	Snow, SMB                       IceSupportParcel
	OpeningSnowKg, PersistentSnowKg int64
	SMBRem                          int64 // denominator SMBRelaxationDays
}

// IceSupportForcingV3 contains actual incident snowfall/frost, two distinct
// phase grants, and a paid sensible credit, all for this support alone. The
// caller must debit phase spending and conductive credit to the named paying
// thermal account, and remove the actual new precipitation from the air once.
type IceSupportForcingV3 struct {
	Snowfall, Frost                     IceSupportParcel
	SublimationRequestKg, MeltRequestKg int64
	SublimationHeatJ, MeltHeatJ         model.WideJ
	ConductionJ                         model.WideJ // positive enters active snow
}

type IceSupportFluxV3 struct {
	Snowfall, Frost, Sublimated, Melted, SMBAdmission, Calved IceSupportParcel
	SublimationHeatSpentJ, MeltHeatSpentJ, ConductionJ        model.WideJ
	StrandedSMBKg                                             int64 // diagnostic, already in Stock.SMB
	CalvingRejected                                           string
}

type IceCalvingPostingV3 struct {
	ReceiptID, SupportEvidenceID  string
	SupportID, WetNodeID, BasinID int
	Parcel                        IceSupportParcel
	CounterpartHIntoNodeJ         model.WideJ
}

type IceCalvingAckV3 struct {
	IceCalvingPostingV3
	Accepted bool
	Reason   string
}

type IceSupportResultV3 struct {
	Stock IceSupportStockV3
	Flux  IceSupportFluxV3
}

type IceSupportQuoteV3 struct {
	cut      string
	posting  IceCalvingPostingV3
	held     IceSupportResultV3
	accepted IceSupportResultV3
}

type IceSupportPreparedV3 struct {
	Stock      IceSupportStockV3 // evaporation-only, same opening day
	Sublimated IceSupportParcel
	HeatSpentJ model.WideJ
}

// InitializeIceSupportV3 is only for fresh D0, not an area-weighted migration
// of an existing pooled snow/ice checkpoint whose origins are unknowable.
func InitializeIceSupportV3(support IceSupport) (IceSupportStockV3, error) {
	if err := checkIceSupport(support); err != nil {
		return IceSupportStockV3{}, err
	}
	return IceSupportStockV3{SupportID: support.ID}, nil
}

// PrepareIceSupportV3 pays only old surface snow. It changes neither day nor
// the SMB inventory. For a staged caller, pass its Stock to QuoteIceSupportV3
// with zero evaporation request and carry this receipt alongside that quote.
func PrepareIceSupportV3(support IceSupport, prior IceSupportStockV3, requestKg int64,
	heatJ model.WideJ) (IceSupportPreparedV3, error) {
	if err := checkIceSupport(support); err != nil {
		return IceSupportPreparedV3{}, err
	}
	if prior.SupportID != support.ID || prior.Day < 0 || prior.Day == math.MaxInt64 ||
		prior.OpeningSnowKg < 0 || prior.PersistentSnowKg < 0 ||
		prior.PersistentSnowKg > min(prior.OpeningSnowKg, prior.Snow.Kg) || prior.SMBRem < 0 || prior.SMBRem >= SMBRelaxationDays ||
		(prior.SMB.Kg == 0 && prior.SMBRem != 0) || requestKg < 0 {
		return IceSupportPreparedV3{}, fmt.Errorf("water: invalid opening V3 ice identity, age, or evaporation request")
	}
	area := support.AreaM2
	snow, err := normalizedIceParcel(prior.Snow, area)
	if err != nil {
		return IceSupportPreparedV3{}, err
	}
	snow, sublimated, heat, err := payIceSupportPhase(snow, requestKg, heatJ,
		model.VaporizationJPerKg+model.FusionJPerKg, area)
	if err != nil {
		return IceSupportPreparedV3{}, err
	}
	prior.Snow = iceSupportParcel(snow, area)
	prior.PersistentSnowKg = max(0, prior.PersistentSnowKg-sublimated.Kg)
	return IceSupportPreparedV3{Stock: prior, Sublimated: sublimated, HeatSpentJ: heat}, nil
}

// QuoteIceSupportV3 runs the local phase ledger with old-stock sublimation,
// real precipitation and heat, then next year's aged accumulation admission.
// The day's potential calving can only use the opening SMB, so new admission
// never escapes in the same step; publication waits for the exact final ACK.
func QuoteIceSupportV3(cut string, support IceSupport, prior IceSupportStockV3,
	forcing IceSupportForcingV3) (IceSupportQuoteV3, error) {
	if cut == "" || forcing.MeltRequestKg < 0 {
		return IceSupportQuoteV3{}, fmt.Errorf("water: invalid V3 ice cut or melt request")
	}
	prepared, err := PrepareIceSupportV3(support, prior, forcing.SublimationRequestKg, forcing.SublimationHeatJ)
	if err != nil {
		return IceSupportQuoteV3{}, err
	}
	prior = prepared.Stock
	area := support.AreaM2
	snow, err := normalizedIceParcel(prior.Snow, area)
	if err != nil {
		return IceSupportQuoteV3{}, err
	}
	smb, err := normalizedIceParcel(prior.SMB, area)
	if err != nil {
		return IceSupportQuoteV3{}, err
	}
	result := IceSupportResultV3{Stock: prior, Flux: IceSupportFluxV3{Snowfall: forcing.Snowfall,
		Frost: forcing.Frost, ConductionJ: forcing.ConductionJ, Sublimated: prepared.Sublimated,
		SublimationHeatSpentJ: prepared.HeatSpentJ}}
	result.Stock.Day++
	for _, deposition := range []IceSupportParcel{forcing.Snowfall, forcing.Frost} {
		incoming, err := normalizedIceParcel(deposition, area)
		if err != nil {
			return IceSupportQuoteV3{}, err
		}
		snow, err = addSupportIce(snow, incoming, area)
		if err != nil {
			return IceSupportQuoteV3{}, err
		}
	}
	snowCold, err := model.AddWideJ(wholeIceEnergy(snow.Sensible, area), forcing.ConductionJ)
	if err != nil {
		return IceSupportQuoteV3{}, err
	}
	snow, err = normalizedIceParcel(IceSupportParcel{Kg: snow.MassKg, ColdJ: snowCold}, area)
	if err != nil {
		return IceSupportQuoteV3{}, err
	}
	snow, result.Flux.Melted, result.Flux.MeltHeatSpentJ, err = payIceSupportPhase(snow,
		forcing.MeltRequestKg, forcing.MeltHeatJ, model.FusionJPerKg, area)
	if err != nil {
		return IceSupportQuoteV3{}, err
	}
	result.Stock.PersistentSnowKg = max(0, result.Stock.PersistentSnowKg-result.Flux.Melted.Kg)
	admission := IceStock{}
	if result.Stock.Day%365 == 0 {
		eligible := min(result.Stock.PersistentSnowKg, max(0, snow.MassKg-result.Stock.OpeningSnowKg))
		snow, admission, err = SplitIceStock(snow, eligible, area)
		if err != nil {
			return IceSupportQuoteV3{}, err
		}
		result.Stock.OpeningSnowKg, result.Stock.PersistentSnowKg = snow.MassKg, snow.MassKg
	}
	result.Stock.Snow, result.Flux.SMBAdmission = iceSupportParcel(snow, area), iceSupportParcel(admission, area)
	nextSMB, out, carry, err := RelaxIceStock(smb, prior.SMBRem, support.Calving != nil, area)
	if err != nil {
		return IceSupportQuoteV3{}, err
	}
	heldSMB, err := addSupportIce(smb, admission, area)
	if err != nil {
		return IceSupportQuoteV3{}, err
	}
	result.Stock.SMB = iceSupportParcel(heldSMB, area)
	held, accepted := result, result
	if support.Calving == nil {
		held.Flux.StrandedSMBKg = heldSMB.MassKg
		return IceSupportQuoteV3{cut: cut, held: held, accepted: held}, nil
	}
	acceptedSMB, err := addSupportIce(nextSMB, admission, area)
	if err != nil {
		return IceSupportQuoteV3{}, err
	}
	accepted.Stock.SMB, accepted.Stock.SMBRem = iceSupportParcel(acceptedSMB, area), carry
	quote := IceSupportQuoteV3{cut: cut, held: held, accepted: accepted}
	if out.MassKg > 0 {
		parcel := iceSupportParcel(out, area)
		h, err := iceSupportEnthalpy(parcel)
		if err != nil {
			return IceSupportQuoteV3{}, err
		}
		route := support.Calving
		quote.posting = IceCalvingPostingV3{
			ReceiptID:         fmt.Sprintf("calving-v3/%s/%d/%d/%d", cut, support.ID, route.BasinID, route.WetNodeID),
			SupportEvidenceID: route.SupportEvidenceID, SupportID: support.ID, WetNodeID: route.WetNodeID,
			BasinID: route.BasinID, Parcel: parcel, CounterpartHIntoNodeJ: h,
		}
		quote.accepted.Flux.Calved = parcel
	}
	return quote, nil
}

func (q IceSupportQuoteV3) Posting() (IceCalvingPostingV3, bool) {
	return q.posting, q.posting.Parcel.Kg != 0
}

// LocalFlux exposes the real local phase quote without exposing a stock that
// could be misused as a commit before the calving acknowledgment arrives.
func (q IceSupportQuoteV3) LocalFlux() IceSupportFluxV3 { return q.held.Flux }

func (q IceSupportQuoteV3) Resolve(cut string, ack *IceCalvingAckV3) (IceSupportResultV3, error) {
	_, posted := q.Posting()
	if cut == "" || cut != q.cut || (ack != nil) != posted || (posted && ack.IceCalvingPostingV3 != q.posting) {
		return IceSupportResultV3{}, fmt.Errorf("water: missing, stale, or altered calving acknowledgment")
	}
	if posted && !ack.Accepted {
		q.held.Flux.StrandedSMBKg = q.held.Stock.SMB.Kg
		q.held.Flux.CalvingRejected = ack.Reason
		return q.held, nil
	}
	return q.accepted, nil
}

func checkIceSupport(s IceSupport) error {
	if s.ID < 0 || s.Cell < 0 || s.Component < 0 || s.AreaM2 <= 0 || s.AreaM2 > maxCellAreaM2 || s.SourcePoints <= 0 ||
		(s.Kind != GroundedIceSupport && s.Kind != ShelfIceSupport) {
		return fmt.Errorf("water: invalid V3 ice support")
	}
	if s.Calving != nil && (s.Calving.WetNodeID < 0 || s.Calving.BasinID < 0 || s.Calving.SupportEvidenceID == "") {
		return fmt.Errorf("water: V3 ice support lacks exact wet-route evidence")
	}
	return nil
}

func normalizedIceParcel(parcel IceSupportParcel, area int64) (IceStock, error) {
	energy, err := model.EnergyFromWideJ(parcel.ColdJ, area)
	if err != nil {
		return IceStock{}, err
	}
	stock := IceStock{MassKg: parcel.Kg, Sensible: energy}
	if err := validateIceStock(stock, area); err != nil {
		return IceStock{}, err
	}
	// Using the effective snow heat capacity, cold cannot imply T <= 0 K.
	bound := new(big.Int).Mul(big.NewInt(parcel.Kg), big.NewInt(-snowHeatCapacity*freshwaterFreezeMK))
	if parcel.Kg > 0 && new(big.Int).Mul(parcel.ColdJ.BigInt(), big.NewInt(1000)).Cmp(bound) <= 0 {
		return IceStock{}, fmt.Errorf("water: V3 ice sensible energy falls outside its thermal domain")
	}
	return stock, nil
}

func addSupportIce(left, right IceStock, area int64) (IceStock, error) {
	if err := addMass(&left.MassKg, right.MassKg); err != nil {
		return IceStock{}, err
	}
	var err error
	left.Sensible, err = model.AddEnergy(left.Sensible, right.Sensible, area)
	return left, err
}

func iceSupportParcel(stock IceStock, area int64) IceSupportParcel {
	return IceSupportParcel{Kg: stock.MassKg, ColdJ: wholeIceEnergy(stock.Sensible, area)}
}

func iceSupportEnthalpy(parcel IceSupportParcel) (model.WideJ, error) {
	fusion := new(big.Int).Mul(big.NewInt(parcel.Kg), big.NewInt(model.FusionJPerKg))
	return model.WideJFromBig(new(big.Int).Sub(parcel.ColdJ.BigInt(), fusion))
}

func payIceSupportPhase(stock IceStock, request int64, grant model.WideJ, factor, area int64) (
	IceStock, IceSupportParcel, model.WideJ, error) {
	if grant.High < 0 {
		return IceStock{}, IceSupportParcel{}, model.WideJ{}, fmt.Errorf("water: negative V3 ice phase grant")
	}
	request = min(request, stock.MassKg)
	if request == 0 || grant == (model.WideJ{}) {
		return stock, IceSupportParcel{}, model.WideJ{}, nil
	}
	budget, err := model.EnergyFromWideJ(grant, area)
	if err != nil {
		return IceStock{}, IceSupportParcel{}, model.WideJ{}, err
	}
	left, spentParcel, spentHeat, err := WarmPhaseIceStock(stock, budget, factor, area)
	if err != nil {
		return IceStock{}, IceSupportParcel{}, model.WideJ{}, err
	}
	if spentParcel.MassKg <= request {
		return left, iceSupportParcel(spentParcel, area), wholeIceEnergy(spentHeat, area), nil
	}
	left, spentParcel, err = SplitIceStock(stock, request, area)
	if err != nil {
		return IceStock{}, IceSupportParcel{}, model.WideJ{}, err
	}
	parcel := iceSupportParcel(spentParcel, area)
	phase := new(big.Int).Mul(big.NewInt(factor), big.NewInt(request))
	spent, err := model.WideJFromBig(new(big.Int).Sub(phase, parcel.ColdJ.BigInt()))
	return left, parcel, spent, err
}
