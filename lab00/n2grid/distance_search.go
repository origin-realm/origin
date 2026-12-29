package n2grid

type distanceSearch struct {
	original, y, rows  []int
	sites, tallest     []int
	bitStart           [DistanceMaxCells]int
	live               [DistanceMaxMass]int
	liveCount, doubled int
	target, height     int
	left               uint64
	stop               DistanceStop

	shell    DistanceShell
	seen     map[uint32]struct{}
	eligible [DistanceMaxMass + 1][DistanceMaxCells]uint8
}

func (s *distanceSearch) charge() bool {
	if s.left == 0 {
		s.stop = DistanceWorkLimit
		return false
	}
	s.left--
	return true
}

// change updates the exact square and occupied list. The input mass bound
// makes signed arithmetic safe in both directions.
func (s *distanceSearch) change(i, delta int) {
	for _, j := range s.live[:s.liveCount] {
		s.rows[i+j] += 2 * delta * s.y[j]
	}
	s.rows[2*i] += delta * delta
	before := s.y[i]
	after := before + delta
	s.y[i] = after
	if before >= 2 {
		s.doubled--
	}
	if after >= 2 {
		s.doubled++
	}
	if before == 0 {
		s.live[s.liveCount] = i
		s.liveCount++
	} else if after == 0 {
		for at, j := range s.live[:s.liveCount] {
			if j == i {
				s.liveCount--
				s.live[at] = s.live[s.liveCount]
				break
			}
		}
	}
}

// searchShell restores the original grid except when it finds a witness.
func (s *distanceSearch) searchShell(net, donors int) DistanceShell {
	s.shell = DistanceShell{NetUnits: net, MaxNetDonors: donors}
	if s.target <= 7 && net > donors {
		s.shell.MaxNetRecipients = donors
		if s.target < 4 || net > donors+1 {
			return s.shell // The most these recipients can gain is too little.
		}
	}
	s.seen = make(map[uint32]struct{})
	var mask uint32
	var used int
	for _, i := range s.sites {
		if s.donorCapacity(donors, i) >= net {
			continue
		}
		// This bin must be used; the other donors can remove at most
		// donorCapacity(donors-1, i) units.
		amount := net - s.donorCapacity(donors-1, i)
		s.shell.ForcedWithdrawals = append(s.shell.ForcedWithdrawals, DistanceDebit{Cell: i, Amount: amount})
		used += amount
		mask |= uint32((uint64(1)<<amount)-1) << s.bitStart[i]
		s.change(i, -amount)
	}
	if used <= net {
		s.withdraw(mask, used, len(s.shell.ForcedWithdrawals))
	}
	if s.stop != DistanceFound {
		for _, d := range s.shell.ForcedWithdrawals {
			s.change(d.Cell, d.Amount)
		}
	}
	return s.shell
}

// withdraw branches on one overfull row of the current subgrid. Every
// lower-peak terminal has a common subgrid with the input; to reach it
// some still-contributing bin of this row must lose at least one unit.
func (s *distanceSearch) withdraw(mask uint32, used, donors int) {
	if !s.charge() {
		return
	}
	s.shell.Work.WithdrawalVisits++
	if _, ok := s.seen[mask]; ok {
		return
	}
	if len(s.seen) == distanceMaxStatesPerShell {
		s.stop = DistanceStateLimit
		return
	}
	s.seen[mask] = struct{}{}
	s.shell.Work.UniqueWithdrawals++

	var branch [DistanceMaxMass]int
	slots := DistanceMaxMass + 1
	for k, v := range s.rows {
		if v <= s.target {
			continue
		}
		if used == s.shell.NetUnits {
			return
		}
		var candidates [DistanceMaxMass]int
		count := 0
		for _, j := range s.sites {
			other := k - j
			if s.canWithdraw(j, donors) && uint(other) < uint(len(s.y)) && s.y[other] != 0 {
				candidates[count] = j
				count++
			}
		}
		if count < slots {
			branch, slots = candidates, count
			if slots <= 1 {
				break
			}
		}
	}
	if slots == DistanceMaxMass+1 {
		if used == s.shell.NetUnits {
			s.shell.Work.FeasibleBases++
			s.placeBase()
			return
		}
		slots = 0
		for _, j := range s.sites {
			if s.canWithdraw(j, donors) {
				branch[slots] = j
				slots++
			}
		}
	}
	for _, j := range branch[:slots] {
		nextDonors := donors
		if s.y[j] == s.original[j] {
			nextDonors++
		}
		next := mask | uint32(1)<<(s.bitStart[j]+s.original[j]-s.y[j])
		s.change(j, -1)
		s.withdraw(next, used+1, nextDonors)
		if s.stop == DistanceFound {
			return
		}
		s.change(j, 1)
		if s.stop != "" {
			return
		}
	}
}

func (s *distanceSearch) canWithdraw(i, donors int) bool {
	return s.y[i] != 0 && (donors < s.shell.MaxNetDonors || s.y[i] < s.original[i])
}

func (s *distanceSearch) placeBase() {
	if s.shell.MaxNetRecipients == 0 {
		s.placeUnits(s.shell.NetUnits)
		return
	}
	// With D=K+1 and at most K recipients, at least one of them gains
	// two units. Cap <=7 permits exactly one such bin and requires it
	// to start empty. No retained double can coexist with it.
	if s.doubled != 0 {
		return
	}
	for i, h := range s.original {
		if h != 0 {
			continue
		}
		if !s.charge() {
			return
		}
		s.shell.Work.DepositTrials++
		if !s.canDose(i, 2) {
			continue
		}
		s.change(i, 2)
		s.placeUnits(s.shell.NetUnits - 2)
		if s.stop == DistanceFound {
			return
		}
		s.change(i, -2)
		if s.stop != "" {
			return
		}
	}
}

func (s *distanceSearch) placeUnits(remaining int) {
	if remaining == 0 {
		s.stop = DistanceFound
		return
	}
	eligible := s.eligible[remaining][:0]
	for i, height := range s.y {
		if height != s.original[i] {
			continue // A net donor is not a net recipient.
		}
		if !s.charge() {
			return
		}
		s.shell.Work.DepositTrials++
		if s.canDeposit(i) {
			eligible = append(eligible, uint8(i))
		}
	}
	s.deposit(eligible, remaining)
}

func (s *distanceSearch) canDeposit(i int) bool {
	return s.canDose(i, 1)
}

func (s *distanceSearch) canDose(i, q int) bool {
	height := s.y[i]
	if height+q > s.height || s.rows[2*i]+q*(2*height+q) > s.target {
		return false
	}
	if s.target <= 7 && height+q >= 2 && s.doubled != 0 {
		return false // two doubled bins alone contribute 8 to their cross row
	}
	for _, j := range s.live[:s.liveCount] {
		if i != j && s.rows[i+j]+2*q*s.y[j] > s.target {
			return false
		}
	}
	return true
}

func (s *distanceSearch) depositSlots(sites int) int {
	if s.target > 7 {
		return sites * s.height
	}
	if s.height == 2 && s.doubled == 0 {
		return sites + 1 // At most one bin can take a second unit.
	}
	return sites
}

// Deposit in nondecreasing bin order. All coefficients are monotone under
// deposits, so a bin rejected at one node cannot reappear below it.
func (s *distanceSearch) deposit(eligible []uint8, remaining int) {
	if !s.charge() {
		return
	}
	s.shell.Work.DepositNodes++
	for at, pos := range eligible {
		if s.depositSlots(len(eligible)-at) < remaining {
			return
		}
		i := int(pos)
		s.change(i, 1)
		if remaining == 1 {
			s.stop = DistanceFound
			return
		}
		next := s.eligible[remaining-1][:0]
		for _, child := range eligible[at:] {
			if !s.charge() {
				break
			}
			s.shell.Work.DepositTrials++
			if s.canDeposit(int(child)) {
				next = append(next, child)
			}
		}
		if s.stop == "" {
			s.deposit(next, remaining-1)
		}
		if s.stop == DistanceFound {
			return
		}
		s.change(i, -1)
		if s.stop != "" {
			return
		}
	}
}
