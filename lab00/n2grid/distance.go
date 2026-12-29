package n2grid

import (
	"cmp"
	"errors"
	"slices"
)

const (
	DistanceSchema   = "0x00.autoconv.distance.u24le.v1"
	DistanceMaxCells = 128
	DistanceMaxMass  = 32
	// DistanceMaxWork bounds charged search events, not elapsed time or individual products.
	DistanceMaxWork           = 300_000_000
	distanceMaxStatesPerShell = 600_000
)

type DistanceStop string

const (
	DistanceCovered    DistanceStop = "covered"
	DistanceWorkLimit  DistanceStop = "work-limit"
	DistanceStateLimit DistanceStop = "state-limit"
	DistanceFound      DistanceStop = "witness"
)

// DistanceOptions requests a distance bound up to MaxTransfers. WorkLimit
// is required and counts deterministic search events.
type DistanceOptions struct {
	TargetPeak   uint64
	MaxTransfers int
	WorkLimit    uint64
}

// DistanceShell describes a search at an exact net unit count. It only
// includes endpoints with at most MaxNetDonors distinct net-decreasing bins.
// When MaxNetRecipients is nonzero, it also bounds distinct net-increasing bins.
type DistanceShell struct {
	NetUnits          int             `json:"net_units"`
	MaxNetDonors      int             `json:"max_net_donors"`
	MaxNetRecipients  int             `json:"max_net_recipients,omitempty"`
	Work              DistanceWork    `json:"work"`
	ForcedWithdrawals []DistanceDebit `json:"forced_withdrawals,omitempty"`
}

// DistanceDebit is a mandatory minimum withdrawal implied by the requested
// shell size and donor ceiling. It is not a claim about an actual move.
type DistanceDebit struct {
	Cell   int `json:"cell"`
	Amount int `json:"amount"`
}

// DistanceWork counts one work unit for each withdrawal visit (including
// deduplication hits), deposit node, and proposed deposit test.
// Per-event work is bounded by DistanceMaxCells and DistanceMaxMass.
type DistanceWork struct {
	WithdrawalVisits  uint64 `json:"withdrawal_visits"`
	UniqueWithdrawals uint64 `json:"unique_withdrawals"`
	FeasibleBases     uint64 `json:"feasible_bases"`
	DepositNodes      uint64 `json:"deposit_nodes"`
	DepositTrials     uint64 `json:"deposit_trials"`
}

func (w DistanceWork) charged() uint64 {
	return w.WithdrawalVisits + w.DepositNodes + w.DepositTrials
}

// DistanceReport gives a necessary transfer lower bound, not an optimum
// unless the independently replayed witness meets MinTransfers. A witness
// can require more transfers than requested: one net donor can need several
// deposits. In that case Pending is not a negative result.
type DistanceReport struct {
	Schema       string          `json:"schema"`
	InputSHA     string          `json:"input_sha256"`
	N            int             `json:"n"`
	Mass         int             `json:"mass"`
	Peak         uint64          `json:"peak,string"`
	TargetPeak   uint64          `json:"target_peak,string"`
	MaxTransfers int             `json:"max_transfers"`
	MaxNetUnits  int             `json:"max_net_units"`
	MinTransfers int             `json:"min_transfers"`
	Stop         DistanceStop    `json:"stop"`
	WorkLimit    uint64          `json:"work_limit"`
	WorkUsed     uint64          `json:"work_used"`
	Refuted      []DistanceShell `json:"refuted"`
	Pending      *DistanceShell  `json:"pending,omitempty"`
	Witness      *EscapeWitness  `json:"witness,omitempty"`
}

// SolveDistanceWithGridBytes certifies a lower bound for a strictly lower
// target on a pinned u24le grid of at most DistanceMaxCells and DistanceMaxMass.
// Every route of k moves has at most k distinct net donors. It can withdraw
// at most the sum of the k largest original heights in net units, regardless
// of its intermediate peaks. The solver excludes necessary endpoint shells,
// not paths individually. A k-move route also has at most k net recipients.
// The solver applies that additional bound when it makes a small-peak shell
// cheaper. A work/storage stop retains only the proven shells.
// The returned grid is non-nil only for an independently verified witness.
func SolveDistanceWithGridBytes(raw []byte, pin string, opts DistanceOptions) (*DistanceReport, []byte, error) {
	if opts.MaxTransfers <= 0 || opts.MaxTransfers > DistanceMaxMass || opts.WorkLimit == 0 || opts.WorkLimit > DistanceMaxWork {
		return nil, nil, errors.New("distance requires 1 to 32 transfers and a work limit from 1 to 300000000")
	}
	x, digest, err := decodeTransfers(raw, pin)
	if err != nil {
		return nil, nil, err
	}
	mass := 0
	for _, h := range x {
		mass += h
		if mass > DistanceMaxMass {
			break
		}
	}
	if len(x) > DistanceMaxCells || mass > DistanceMaxMass {
		return nil, nil, errors.New("distance requires at most 128 cells and total mass at most 32")
	}
	rows, err := transferSquare(x)
	if err != nil {
		return nil, nil, err
	}
	peak := slices.Max(rows)
	if opts.TargetPeak >= peak {
		return nil, nil, errors.New("distance requires a strictly lower target peak")
	}

	s := newDistanceSearch(x, rows, int(opts.TargetPeak), opts.WorkLimit)
	report := &DistanceReport{
		Schema: DistanceSchema, InputSHA: digest, N: len(x), Mass: mass, Peak: peak, TargetPeak: opts.TargetPeak,
		MaxTransfers: opts.MaxTransfers, MaxNetUnits: s.donorCapacity(opts.MaxTransfers, -1),
		MinTransfers: 1, WorkLimit: opts.WorkLimit,
		Refuted: []DistanceShell{{NetUnits: 0, MaxNetDonors: 0}},
	}
	for net := 1; net <= report.MaxNetUnits; net++ {
		shell := s.searchShell(net, min(net, opts.MaxTransfers))
		report.WorkUsed += shell.Work.charged()
		if s.stop == "" {
			report.Refuted = append(report.Refuted, shell)
			// All smaller shells are also closed under at least this donor
			// ceiling (a shell of d units has at most d net donors).
			for report.MinTransfers <= opts.MaxTransfers &&
				s.donorCapacity(report.MinTransfers, -1) <= net {
				report.MinTransfers++
			}
			continue
		}
		report.Stop, report.Pending = s.stop, &shell
		if s.stop != DistanceFound {
			return report, nil, nil
		}
		witness, grid, err := distanceReplay(x, rows, s.y, net, peak, opts.TargetPeak)
		if err != nil {
			return nil, nil, err
		}
		report.Witness = witness
		return report, grid, nil
	}
	report.Stop = DistanceCovered
	return report, nil, nil
}

func newDistanceSearch(x []int, rows []uint64, target int, limit uint64) *distanceSearch {
	s := &distanceSearch{
		original: x, y: slices.Clone(x), rows: make([]int, len(rows)), target: target, left: limit,
		sites: occupiedEscapeCells(x),
	}
	for i, v := range rows {
		s.rows[i] = int(v)
	}
	for (s.height+1)*(s.height+1) <= target {
		s.height++
	}
	start := 0
	for _, i := range s.sites {
		s.bitStart[i] = start
		start += x[i]
		if x[i] >= 2 {
			s.doubled++
		}
	}
	s.liveCount = copy(s.live[:], s.sites)
	s.tallest = slices.Clone(s.sites)
	slices.SortStableFunc(s.tallest, func(i, j int) int { return cmp.Compare(x[j], x[i]) })
	return s
}

// donorCapacity is the largest amount an endpoint can net withdraw using
// the indicated number of original bins, optionally excluding one bin.
func (s *distanceSearch) donorCapacity(donors, except int) (units int) {
	for _, i := range s.tallest {
		if donors == 0 {
			break
		}
		if i != except {
			units += s.original[i]
			donors--
		}
	}
	return
}

func distanceReplay(x []int, rows []uint64, y []int, units int, peak, target uint64) (*EscapeWitness, []byte, error) {
	var donors, sites []DistanceDebit
	moved, received := 0, 0
	for i, start := range x {
		delta := y[i] - start
		if delta < 0 {
			donors = append(donors, DistanceDebit{Cell: i, Amount: -delta})
			moved -= delta
		}
		if delta > 0 {
			sites = append(sites, DistanceDebit{Cell: i, Amount: delta})
			received += delta
		}
	}
	if moved != units || received != units {
		return nil, nil, errors.New("inconsistent distance witness mass")
	}
	// Matching net supply and demand needs no relay: the sets are disjoint.
	// Greedy matching provides a legal route, not a shortest-route claim.
	// Prefer matching large amounts so a split is not introduced when
	// both sides can transfer multiple units together.
	slices.SortStableFunc(donors, compareDistanceDebit)
	slices.SortStableFunc(sites, compareDistanceDebit)
	var moves []move
	for j, i := 0, 0; j < len(donors) && i < len(sites); {
		donor, recipient := &donors[j], &sites[i]
		amount := min(donor.Amount, recipient.Amount)
		moves = append(moves, move{j: donor.Cell, i: recipient.Cell, s: amount})
		donor.Amount -= amount
		recipient.Amount -= amount
		if donor.Amount == 0 {
			j++
		}
		if recipient.Amount == 0 {
			i++
		}
	}
	w, grid, err := replayEscape(x, rows, moves, peak)
	if err != nil {
		return nil, nil, err
	}
	if w.FinalPeak > target || !slices.Equal(grid, transferBytes(y)) {
		return nil, nil, errors.New("inconsistent distance witness endpoint")
	}
	return w, grid, nil
}

func compareDistanceDebit(a, b DistanceDebit) int {
	return cmp.Compare(b.Amount, a.Amount)
}
