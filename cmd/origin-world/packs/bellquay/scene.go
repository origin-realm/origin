package bellquay

import (
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/bellquay"
	"github.com/origin-realm/origin/worldpack/pack"
)

func bellScene(s state) pack.PerspectiveScene {
	var low, high rules.Duty
	for _, duty := range s.Notice.Duties {
		switch duty.ID {
		case "low-bell":
			low = duty
		case "high-bell":
			high = duty
		}
	}
	if low.ID == "" || high.ID == "" {
		return pack.PerspectiveScene{}
	}
	// After at completed steps the next move spends world moment at. The
	// register, not a queued change, is what this sign can speak from.
	at := len(s.Choices)
	now := int64(at)
	highHolder := openBellKeeper(high)
	switch {
	case at >= len(opening):
		return pack.PerspectiveScene{Line: `Closing ledger: ` + bellEnding(`low bell`, low) + "; " + bellEnding(`high bell`, high) + "."}
	case now > low.Due:
		line := bellEnding(`low bell`, low) + ". "
		if highHolder != "" && now == high.Due {
			return pack.PerspectiveScene{
				Line:   line + `The final turn falls to ` + keeperName(highHolder) + ` to ring the high bell; no turns remain.`,
				Offers: []pack.PerspectiveOffer{bellOffer(keeperName(highHolder)+`: ring the high bell`, highHolder+"-fulfil-high")},
			}
		}
		return pack.PerspectiveScene{Line: line + `The high-bell signup deadline passed too; no high-bell duty remains for the final turn.`}
	case now == low.Due:
		return atLowBell(s.Notice, low, high, now)
	case at == 0 && low.Status == "free" && high.Status == "free":
		return pack.PerspectiveScene{
			Line: `To ring both bells, claim one each in the first two turns; once low is due, claiming high means giving one up.`,
			Offers: []pack.PerspectiveOffer{
				bellOffer(`Ren: claim the low bell`, "ren-claim-low"),
				bellOffer(`Mira: claim the low bell`, "mira-claim-low"),
				bellOffer(`Mira: claim the high bell`, "mira-claim-high"),
			},
		}
	case low.Status == "free":
		line := `After one more turn, sign-ups for the low bell close.`
		if highHolder != "" {
			line = `The high bell is assigned to ` + keeperName(highHolder) + ". " + line
		}
		return pack.PerspectiveScene{
			Line: line,
			Offers: []pack.PerspectiveOffer{
				bellOffer(`Ren: claim the low bell`, "ren-claim-low"),
				bellOffer(`Mira: claim the low bell`, "mira-claim-low"),
			},
		}
	case high.Status == "free" && now < high.Due:
		if lowHolder := openBellKeeper(low); lowHolder != "" {
			other := otherBellKeeper(lowHolder)
			return pack.PerspectiveScene{
				Line:   `The low bell is assigned to ` + keeperName(lowHolder) + `. To cover both bells, register high this turn to avoid a conflict next turn.`,
				Offers: []pack.PerspectiveOffer{bellOffer(keeperName(other)+`: claim the high bell`, other+"-claim-high")},
			}
		}
	}
	return pack.PerspectiveScene{Line: `The public ledger already has a registration; a bell can be rung only when it is due. Ringing it early does not count.`}
}

func atLowBell(notice rules.Notice, low, high rules.Duty, now int64) pack.PerspectiveScene {
	line := lastLowClaim(notice, now)
	if line != "" {
		line += " "
	}
	holder := openBellKeeper(low)
	highFree := high.Status == "free" && now < high.Due
	if holder == "" {
		if low.Status == "open" {
			return pack.PerspectiveScene{Line: `The low bell is registered, but the public ledger has no verifiable person on duty.`}
		}
		line += bellEnding(`low bell`, low) + `; cannot reclaim now.`
		if !highFree {
			return pack.PerspectiveScene{Line: line}
		}
		return pack.PerspectiveScene{
			Line: line + " " + `A high-bell signup is still needed.`,
			Offers: []pack.PerspectiveOffer{
				bellOffer(`Ren: claim the high bell`, "ren-claim-high"),
				bellOffer(`Mira: claim the high bell`, "mira-claim-high"),
			},
		}
	}
	name := keeperName(holder)
	offers := []pack.PerspectiveOffer{bellOffer(name+`: ring the low bell`, holder+"-fulfil-low")}
	line += `Only ` + name + ` can ring low next turn; proxy rejection costs a turn.`
	if highFree {
		other := otherBellKeeper(holder)
		line += " " + `Claim high; lose low.`
		offers = append(offers, bellOffer(keeperName(other)+`: switch to claim the high bell`, other+"-claim-high"))
	}
	return pack.PerspectiveScene{Line: line, Offers: offers}
}

func bellOffer(label, value string) pack.PerspectiveOffer {
	return pack.PerspectiveOffer{Label: label, Control: "choice", Value: value}
}

func lastLowClaim(notice rules.Notice, now int64) string {
	if n := len(notice.Actions); n > 0 {
		last := notice.Actions[n-1]
		name := keeperName(last.Actor)
		if last.Moment == spec.WorldMoment(now-1) && last.Verb == "undertake-low-bell" && name != "" {
			switch last.Result {
			case "granted":
				return name + ` claimed the low bell.`
			case "denied":
				return name + `'s low-bell claim was denied.`
			}
		}
	}
	return ""
}

func openBellKeeper(duty rules.Duty) string {
	if duty.Status == "open" && duty.Holder != nil && keeperName(*duty.Holder) != "" {
		return *duty.Holder
	}
	return ""
}

func keeperName(id string) string {
	switch id {
	case "ren":
		return "Ren"
	case "mira":
		return "Mira"
	default:
		return ""
	}
}

func otherBellKeeper(holder string) string {
	if holder == "ren" {
		return "mira"
	}
	return "ren"
}

// Only an open duty past its moment has missed its chance; the old registry
// intentionally keeps its status as "open", so don't turn this line into law.
func bellEnding(name string, duty rules.Duty) string {
	switch duty.Status {
	case "fulfilled":
		return name + ` fulfilled`
	case "withdrawn":
		return name + ` commitment withdrawn`
	case "free":
		return name + ` never claimed`
	case "open":
		return name + ` missed its due turn`
	default:
		return name + ` not verifiable`
	}
}
