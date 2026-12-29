package cloudlanding

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"strings"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

// DryCapacity is the native receiver's 917/108 flotation computation. It
// returns total dry-ice support, not just a weather offer or the optical area.
type DryCapacity func(carrierIceKg int64) int64

type WetPlan struct {
	offer            Offer
	node             int
	warmJ, reservedJ model.WideJ
	groups           []wetGroup
	reasons          []string
}

type wetGroup struct {
	paid  Phases
	extra bool
	posts []wetstep.Posting
}

type WetResult struct {
	Confirmation
	Receipts      []wetstep.PostingReceipt
	ExtraReceipts []wetstep.PostingReceipt
	Reasons       []string
}

// QuoteWet prepares actual recipient operations, not atmospheric settlement.
// Stock is the exact current node after its earlier source postings, before
// this rain or melt. A whole-cloud or unsupported call cannot create ice.
// One node/run cut owns one open-snow heat window; the host must not reopen
// that window for vapor-funded snow or a second cloud offer in this cut.
func QuoteWet(o Offer, node int, support wetstep.Support, stock wetstep.NodeStock, capacity DryCapacity) (WetPlan, error) {
	if !o.valid() || node < 0 || support.Cell != o.Cell || support.AreaM2 != o.AreaM2 || support.AreaM2 > math.MaxInt64/900 ||
		stock.Column.LiquidKg < 0 || stock.Column.IceKg < 0 || stock.FloatingSnowKg < 0 {
		return WetPlan{}, fmt.Errorf("cloud landing: invalid wet cut, stock, or original receiving support")
	}
	p := WetPlan{offer: o, node: node}
	if support.Class != wetstep.CertifiedOpen || stock.Column.LiquidKg == 0 {
		p.reasons = append(p.reasons, "no certified exposed wet recipient with actual liquid")
		return p, nil
	}
	due := o.allowable()
	if due.LiquidKg > 0 {
		rain := min(due.LiquidKg, math.MaxInt64-stock.Column.LiquidKg)
		if err := p.addGroup(Phases{LiquidKg: rain}, []wetstep.Posting{{
			ReceiptID: o.id() + "/rain", Node: node, Kind: wetstep.Rain, SurfaceSupportM2: support.AreaM2,
			LiquidKg: rain}}); err != nil {
			return WetPlan{}, err
		}
	}
	if due.IceKg == 0 && o.Request.IceKg == 0 {
		return p, nil
	}
	den := support.AreaM2 * 900 // optical scaling only; never the flotation-density ratio
	covered := min(stock.Column.IceKg, den)
	hi, lo := bits.Mul64(uint64(due.IceKg), uint64(covered))
	dryShare, _ := bits.Div64(hi, lo, uint64(den))
	dryOffer := int64(dryShare)
	if dryOffer > 0 && covered/900 > 0 && capacity != nil {
		limit := capacity(stock.Column.IceKg)
		if limit < 0 || limit > stock.Column.IceKg {
			return WetPlan{}, fmt.Errorf("cloud landing: impossible dry flotation allowance")
		}
		paid := min(dryOffer, max(0, limit-stock.FloatingSnowKg))
		if paid > 0 {
			h, err := solidEnthalpy(paid)
			if err != nil {
				return WetPlan{}, err
			}
			if err := p.addGroup(Phases{IceKg: paid}, []wetstep.Posting{{ReceiptID: o.id() + "/dry-snow", Node: node,
				Kind: wetstep.Snow, SurfaceSupportM2: covered / 900, FloatingSnowKg: paid, CounterpartHIntoNodeJ: h}}); err != nil {
				return WetPlan{}, err
			}
		}
		if paid < dryOffer {
			p.reasons = append(p.reasons, "actual dry flotation room insufficient")
		}
	} else if dryOffer > 0 {
		p.reasons = append(p.reasons, "no represented dry contact or receiver flotation capacity")
	}
	openArea, openOffer := (den-covered)/900, due.IceKg-dryOffer
	if openOffer == 0 && o.Request.IceKg == 0 {
		return p, nil
	}
	// Rain already has a prepared parcel, but it is not a source of the heat
	// used here. Cap only the available integer liquid storage; never credit
	// the uncommitted rain to stock before computing the warm window.
	postedRain := int64(0)
	for _, group := range p.groups {
		postedRain += group.paid.LiquidKg
	}
	room := math.MaxInt64 - stock.Column.LiquidKg - postedRain
	maxOldMelt := min(room, openOffer)
	maxCombinedMelt := maxOldMelt + min(room-maxOldMelt, o.Request.IceKg)
	// Quote one real warm window for both donors. The old-cloud part is
	// partitioned from this quote below. A vapor candidate must use only
	// this same window's remainder, not query the node a second time.
	melt, err := heat.QuoteOpenSnowMeltV3(o.id()+"/open-snow", node, support, stock, openArea, maxCombinedMelt, model.WideJ{})
	if err != nil {
		return WetPlan{}, err
	}
	p.warmJ = melt.MeltHeatJ
	paidMelt := min(openOffer, melt.AcceptedKg)
	if paidMelt > 0 {
		oldPosts := make([]wetstep.Posting, len(melt.Posts))
		for i, post := range melt.Posts {
			oldPosts[i], err = splitWetPost(post, paidMelt, melt.AcceptedKg)
			if err != nil {
				return WetPlan{}, err
			}
			if post.Kind == wetstep.OpenSnowMelt {
				p.reservedJ = oldPosts[i].MeltHeatIntoNodeJ
			}
		}
		if err := p.addGroup(Phases{IceKg: paidMelt}, oldPosts); err != nil {
			return WetPlan{}, err
		}
	}
	if paidMelt < due.IceKg-dryOffer {
		p.reasons = append(p.reasons, "actual exposed liquid contact or named warm allowance insufficient")
	}
	return p, nil
}

// RemainingWarmJ is unreserved heat in the single opening snowfall window.
// Reserved old-cloud heat is not offered again during the cut, even if a
// later wet acknowledgment rejects that whole old-cloud deposit.
func (p WetPlan) RemainingWarmJ() (model.WideJ, error) {
	return model.WideJFromBig(new(big.Int).Sub(p.warmJ.BigInt(), p.reservedJ.BigInt()))
}

// CheckOrdinarySnow verifies the integrated vapor-funded posts against that
// one shared window before the native wet update. It ignores other nodes and
// other phase processes; they own separate authorized thermal accounts.
func (p WetPlan) CheckOrdinarySnow(posts []wetstep.Posting) error {
	if p.reservedJ == (model.WideJ{}) {
		return nil // no old-cloud spending shares this ordinary receiver window
	}
	left, err := p.RemainingWarmJ()
	if err != nil {
		return err
	}
	used := new(big.Int)
	for _, post := range posts {
		if post.Node == p.node && post.Kind == wetstep.OpenSnowMelt {
			if post.MeltHeatIntoNodeJ.High < 0 {
				return fmt.Errorf("cloud landing: negative vapor-funded melt grant")
			}
			used.Add(used, post.MeltHeatIntoNodeJ.BigInt())
		}
	}
	if used.Cmp(left.BigInt()) > 0 {
		return fmt.Errorf("cloud landing: old cloud and ordinary snowfall reused the same heat window")
	}
	return nil
}

func (p *WetPlan) addGroup(paid Phases, posts []wetstep.Posting) error {
	if paid == (Phases{}) {
		return nil
	}
	if len(posts) == 0 || paid.LiquidKg != 0 && paid.IceKg != 0 {
		return fmt.Errorf("cloud landing: a wet material group must have one phase source and real posts")
	}
	// Reserve climate and extra covered receipts separately. Partition the
	// already heat-authorized posting; do not reopen the melt window.
	remaining := p.offer.Request
	for _, group := range p.groups {
		if !group.extra {
			remaining.LiquidKg -= group.paid.LiquidKg
			remaining.IceKg -= group.paid.IceKg
		}
	}
	inside := Phases{min(paid.LiquidKg, remaining.LiquidKg), min(paid.IceKg, remaining.IceKg)}
	for _, part := range []struct {
		phases Phases
		extra  bool
		suffix string
	}{{inside, false, "/request"}, {Phases{paid.LiquidKg - inside.LiquidKg, paid.IceKg - inside.IceKg}, true, "/extra"}} {
		if part.phases == (Phases{}) {
			continue
		}
		group := wetGroup{paid: part.phases, extra: part.extra}
		for _, post := range posts {
			split, err := splitWetPost(post, part.phases.LiquidKg+part.phases.IceKg, paid.LiquidKg+paid.IceKg)
			if err != nil {
				return err
			}
			switch post.Kind {
			case wetstep.HeatOnly:
				split.ReceiptID = strings.TrimSuffix(post.ReceiptID, ":heat") + part.suffix + ":heat"
			case wetstep.OpenSnowMelt:
				split.ReceiptID = strings.TrimSuffix(post.ReceiptID, ":liquid") + part.suffix + ":liquid"
			default:
				split.ReceiptID += part.suffix
			}
			split.SourceSurfaceID = p.offer.SurfaceID
			group.posts = append(group.posts, split)
		}
		p.groups = append(p.groups, group)
	}
	return nil
}

func splitWetPost(post wetstep.Posting, kg, total int64) (wetstep.Posting, error) {
	for _, part := range []*int64{&post.LiquidKg, &post.FloatingSnowKg} {
		if *part != 0 && *part != total {
			return wetstep.Posting{}, fmt.Errorf("cloud landing: recipient altered the quoted phase quantity")
		}
		if *part != 0 {
			*part = kg
		}
	}
	for _, energy := range []*model.WideJ{&post.LiquidSensibleJ, &post.FloatingSnowSensibleJ, &post.IncomingSnowSensibleJ,
		&post.MeltHeatIntoNodeJ, &post.CounterpartHIntoNodeJ} {
		if *energy == (model.WideJ{}) || kg == total {
			continue
		}
		var scaled, remainder big.Int
		scaled.Mul(energy.BigInt(), big.NewInt(kg)).QuoRem(&scaled, big.NewInt(total), &remainder)
		if remainder.Sign() != 0 {
			return wetstep.Posting{}, fmt.Errorf("cloud landing: cannot divide a nonuniform phase heat grant")
		}
		var err error
		*energy, err = model.WideJFromBig(&scaled)
		if err != nil {
			return wetstep.Posting{}, err
		}
	}
	return post, nil
}

// Postings returns immutable-owned proposals for the one native wet step.
func (p WetPlan) Postings() []wetstep.Posting {
	var posts []wetstep.Posting
	for _, group := range p.groups {
		posts = append(posts, group.posts...)
	}
	return posts
}

// ConfirmWet is called on the exact receipts of that same final candidate.
// A half-accepted melt (heat or material but not both) aborts the enclosing
// candidate; it is never treated as a harmless rejection of the old cloud.
func (p WetPlan) ConfirmWet(cut, schedule string, receipts []wetstep.PostingReceipt) (WetResult, error) {
	if !p.offer.valid() || cut != p.offer.OpeningCut || schedule != p.offer.ScheduleID {
		return WetResult{}, fmt.Errorf("cloud landing: unrelated final wet acknowledgment")
	}
	wanted := make(map[string]wetstep.Posting)
	for _, post := range p.Postings() {
		wanted[post.ReceiptID] = post
	}
	actual := make(map[string]wetstep.PostingReceipt, len(wanted))
	for _, receipt := range receipts {
		expect, ours := wanted[receipt.ReceiptID]
		if !ours {
			continue
		}
		if _, seen := actual[receipt.ReceiptID]; seen || expect != receipt.Posting {
			return WetResult{}, fmt.Errorf("cloud landing: changed or duplicate final wet receipt")
		}
		actual[receipt.ReceiptID] = receipt
	}
	if len(actual) != len(wanted) {
		return WetResult{}, fmt.Errorf("cloud landing: missing final wet acknowledgment")
	}
	out := WetResult{Reasons: append([]string(nil), p.reasons...)}
	paid := Phases{}
	acceptedExtra := Phases{}
	hIntoWet := new(big.Int)
	for _, group := range p.groups {
		accepted := actual[group.posts[0].ReceiptID].Accepted
		for _, post := range group.posts {
			r := actual[post.ReceiptID]
			if r.Accepted != accepted {
				return WetResult{}, fmt.Errorf("cloud landing: wet heat and phase material did not have one atomic outcome")
			}
			out.Receipts = append(out.Receipts, r)
			if accepted {
				hIntoWet.Add(hIntoWet, post.CounterpartHIntoNodeJ.BigInt())
				if group.extra {
					out.ExtraReceipts = append(out.ExtraReceipts, r)
				}
			} else if r.Reason != "" {
				out.Reasons = append(out.Reasons, r.Reason)
			}
		}
		if accepted {
			paid.LiquidKg += group.paid.LiquidKg
			paid.IceKg += group.paid.IceKg
			if group.extra {
				acceptedExtra.LiquidKg += group.paid.LiquidKg
				acceptedExtra.IceKg += group.paid.IceKg
			}
		}
	}
	confirmed, err := p.offer.confirmation(paid)
	if err != nil {
		return WetResult{}, err
	}
	if confirmed.Extra.LiquidKg > acceptedExtra.LiquidKg || confirmed.Extra.IceKg > acceptedExtra.IceKg {
		return WetResult{}, fmt.Errorf("cloud landing: surplus lacks its independent accepted receiving group")
	}
	if hIntoWet.Cmp(confirmed.PhaseIntoReceiverJ.BigInt()) != 0 {
		return WetResult{}, fmt.Errorf("cloud landing: actual wet node enthalpy does not match debited old-cloud phase")
	}
	out.Confirmation = confirmed
	return out, nil
}
