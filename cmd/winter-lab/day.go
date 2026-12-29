package main

import (
	"fmt"
	"strings"
)

func (s *State) doWork(rows []*Life, i int, op string, weather Weather, omit omission) {
	p, l := &s.People[i], rows[i]
	x := &s.Sites[p.Site]
	deny := func(why string) { l.work(op, 0, false, op+": "+why) }
	verb, n := splitQty(op)
	if n == 0 {
		deny("quantity must be an integer from 1 to 99")
		return
	}
	if strings.HasPrefix(verb, "give:") {
		if !l.can(1) {
			deny("not enough time")
			return
		}
		ok, why := transfer(s, rows, i, verb, n, omit)
		if !ok {
			deny(why)
			return
		}
		l.work(op, 1, true, why)
		p.Public = op
		return
	}
	if strings.HasPrefix(verb, "walk:") {
		if len(l.Work.Watches) > 0 || n != 1 {
			deny("fire watch assigned or invalid destination quantity")
			return
		}
		if !l.can(2) {
			deny("walking needs two hours")
			return
		}
		for j, y := range s.Sites {
			if verb == "walk:"+y.Name && j != p.Site {
				p.Site = j
				l.work(op, 2, true, "walked to "+y.Name)
				p.Public = op
				return
			}
		}
		deny("destination must be another site")
		return
	}
	cost := 0
	switch verb {
	case "forage", "sew-coat":
		cost = 3
	case "gather-wood", "get-water", "rest":
		cost = 2
	case "make-spear", "preserve-meat", "warm":
		cost = 1
	case "watch-fire":
		cost = 4
	default:
		if isHunt(op) {
			deny("a hunt must be the first action")
		} else {
			deny("unknown action")
		}
		return
	}
	if !l.can(cost * n) {
		deny(fmt.Sprintf("need %d hours; only %d remain", cost*n, l.Work.Budget-l.Work.Spent))
		return
	}
	why := ""
	switch verb {
	case "forage":
		if x.Roots < n {
			deny("not enough roots")
			return
		}
		x.Roots -= n
		p.Food += n
		why = fmt.Sprintf("dug %d food", n)
	case "gather-wood":
		if x.Sticks < 4*n {
			deny("not enough sticks")
			return
		}
		x.Sticks -= 4 * n
		p.Wood += 4 * n
		why = fmt.Sprintf("gathered %d wood", 4*n)
	case "get-water":
		if weather.SnowMicrometres == 0 || p.Wood < n {
			deny("melting snow needs snow and wood")
			return
		}
		p.Wood -= n
		p.Water += 4 * n
		why = fmt.Sprintf("melted %d water", 4*n)
	case "make-spear":
		if n != 1 || p.Wood < 1 {
			deny("make one spear at a time, using one wood")
			return
		}
		p.Wood--
		p.Spear = 4
		why = "made a spear with four uses"
	case "sew-coat":
		if n != 1 || p.Food < 2 {
			deny("sew one coat at a time, using two food")
			return
		}
		p.Food -= 2
		p.Coat = 12
		why = "sewed a coat for twelve nights"
	case "preserve-meat":
		if p.Left+p.Fresh < n {
			deny("not enough meat")
			return
		}
		p.takeMeat(n)
		p.Food += n
		why = fmt.Sprintf("preserved %d food", n)
	case "watch-fire":
		if len(x.Watches)+n > 2 || p.Wood < n {
			deny("not enough free watches or wood")
			return
		}
		p.Wood -= n
		for k := 0; k < n; k++ {
			x.Watches = append(x.Watches, i+1)
			l.Work.Watches = append(l.Work.Watches, i+1)
		}
		why = fmt.Sprintf("watched %d fire shifts, using %d wood", n, n)
	case "warm":
		if p.Wood < n {
			deny("not enough wood")
			return
		}
		p.Wood -= n
		p.Cold = max(0, p.Cold-2*n)
		why = fmt.Sprintf("warmed privately %d times", n)
	case "rest":
		p.Tired = max(0, p.Tired-4*n)
		p.Wound = max(0, p.Wound-n)
		why = fmt.Sprintf("rested for %d hours", 2*n)
	}
	l.work(op, cost*n, true, why)
	p.Public = op
}
func (s *State) finishDay(l *Life, mk int, omit omission) {
	p := &s.People[l.ID-1]
	x := &s.Sites[p.Site]
	if p.Left+p.Fresh > 0 {
		p.takeMeat(1)
		p.Hunger = max(0, p.Hunger-2)
	} else {
		eat(&p.Food, &p.Hunger)
	}
	eat(&p.Water, &p.Thirst)
	l.Work.Perished = p.Left
	if p.Left > 0 {
		l.Result += fmt.Sprintf("; %d portions of meat spoiled", p.Left)
	}
	p.Left, p.Fresh = p.Fresh, 0
	l.Work.Watches = nil
	for slot, src := range x.Watches {
		if omit.hides(src, l.ID) {
			continue
		}
		l.Work.Watches = append(l.Work.Watches, src)
		if src != l.ID {
			l.help(src, fmt.Sprintf("watched fire shift %d", slot+1))
		}
	}
	l.Work.Heat = 3 * len(l.Work.Watches)
	loss := 3
	if mk < 253150 {
		loss++
	}
	if p.Age >= 55*365 {
		loss++
	}
	if p.Coat > 0 {
		loss--
	}
	l.Work.Chill = loss
	p.Cold = max(0, p.Cold+loss-l.Work.Heat)
	p.Coat = max(0, p.Coat-1)
	p.Age++
	if l.Work.Spent == l.Work.Budget {
		p.Tired++
	} else {
		p.Tired = max(0, p.Tired-1)
	}
	p.Last += fmt.Sprintf("Day %d: %s; %d fire shifts, cold %d, hunger %d, thirst %d after the night. ", s.Day, l.Result, len(l.Work.Watches), p.Cold, p.Hunger, p.Thirst)
	p.Dead = deathReason(p.Body)
	l.After = p.Body
	l.EndPlace = x.Name
	l.Death = p.Dead
}

func secondRound(s *State, answers []Answer, weather []Weather, omit omission) []Entry {
	n := len(s.People)
	plans := make([]Pick, n)
	for _, a := range answers {
		plans[a.ID-1] = a.Pick
	}
	var entries []Entry
	for off := 0; s.Day <= s.LastDay && (off < 2 || len(active(*s)) == 0); off++ {
		e := Entry{Day: s.Day, Weather: weather[s.Day-1], People: []Life{}}
		rows := make([]*Life, n)
		for j := range s.Sites {
			s.Sites[j].Watches = nil
		}
		ops := make([][]string, n)
		for i, p := range s.People {
			if p.Dead != "" {
				continue
			}
			want := plans[i].Days[off]
			l := &Life{ID: i + 1, Place: s.Sites[p.Site].Name, Seen: secondScene(*s, i+1, e.Weather), Want: want, OK: true, Before: p.Body, Work: &Worklog{Budget: hours(p)}}
			rows[i] = l
			if strings.TrimSpace(want) != "" {
				a := strings.Split(want, "+")
				if len(a) > 8 {
					l.work(want, 0, false, "at most eight actions per day")
				} else {
					for _, op := range a {
						ops[i] = append(ops[i], strings.TrimSpace(op))
					}
				}
			}
		}
		if off == 0 {
			communicate(s, rows, plans, omit)
		}
		for i := range s.People {
			s.People[i].Public = ""
		}
		e.Hauls = s.hauls(rows, ops, omit)
		for k := 0; k < 8; k++ {
			for j := 0; j < n; j++ {
				i := (j + s.Day - 1 + k) % n
				if k < len(ops[i]) {
					s.doWork(rows, i, ops[i][k], e.Weather, omit)
				}
			}
		}
		for _, l := range rows {
			if l == nil {
				continue
			}
			s.finishDay(l, e.Weather.AirMK, omit)
			e.People = append(e.People, *l)
		}
		consumeBrowse(s)
		e.Sites = append([]Site(nil), s.Sites...)
		entries = append(entries, e)
		s.Day++
	}
	return entries
}
