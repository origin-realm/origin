package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Pick struct {
	Days  []string `json:"days"`
	Say   string   `json:"say,omitempty"`
	To    int      `json:"to,omitempty"`
	Teach int      `json:"teach,omitempty"`
	Note  string   `json:"note,omitempty"`
}

func valid(p Pick, length int) bool {
	if len(p.Days) != length || utf8.RuneCountInString(p.Say) > 400 || utf8.RuneCountInString(p.Note) > 400 ||
		p.To < 0 || p.Teach < 0 || (p.Say == "") != (p.To == 0) {
		return false
	}
	for _, x := range p.Days {
		if utf8.RuneCountInString(x) > 120 {
			return false
		}
	}
	return true
}

type Body struct {
	Cold, Hunger, Thirst, Tired, Wound, Age int
	Food, Water, Wood, Spear, Coat          int
	Skill                                   bool
	Fresh                                   int `json:",omitempty"`
	Left                                    int `json:",omitempty"`
}
type Resident struct {
	Body
	Site          int
	Dead          string
	Memory, Inbox []string
	Last, Public  string
}
type Site struct {
	Name                                     string
	Roots, Game, Browse, Sticks, Fire, LitBy int
	Watches                                  []int `json:",omitempty"`
}
type State struct {
	Day, LastDay     int
	WeatherDigest    string
	RulebookRevision string `json:",omitempty"`
	Second           bool   `json:",omitempty"`
	Silent           bool
	People           []Resident
	Sites            []Site
}
type Life struct {
	ID                   int
	Place, Seen, Want    string
	OK                   bool
	Result, Note, Social string
	Help                 []string
	Death                string
	Before, After        Body
	EndPlace             string
	Providers            []int
	Work                 *Worklog `json:",omitempty"`
}
type Entry struct {
	Day     int
	Weather Weather
	Hauls   []Haul `json:",omitempty"`
	People  []Life
	Sites   []Site
}

func (w winterRealm) initial() State {
	s := State{Day: 1, LastDay: len(w.weather.Days), Silent: w.silent,
		WeatherDigest: string(w.weatherDigest), Second: w.version() == 2}
	n := w.people
	if s.Second {
		return startSecond(s, n)
	}
	s.RulebookRevision = rulesOneBook
	for i, name := range []string{"RockShelter", "OpenWoods", "Riverbank"} {
		c := (n + 2 - i) / 3
		s.Sites = append(s.Sites, Site{Name: name, Roots: []int{28, 54, 40}[i] * c, Game: []int{6, 11, 9}[i] * c, Browse: []int{38, 77, 66}[i] * c, Sticks: []int{29, 61, 35}[i] * c})
	}
	for i := 0; i < n; i++ {
		s.People = append(s.People, Resident{Body: Body{Age: (18+13*i%44)*365 + 37*i%365, Food: 4, Water: 3, Wood: 2, Skill: i%4 == 0}, Site: i % 3})
	}
	return s
}
func active(s State) []int {
	var ids []int
	if s.Day <= s.LastDay {
		for i, p := range s.People {
			if p.Dead == "" {
				ids = append(ids, i+1)
			}
		}
	}
	return ids
}
func scene(s State, id int, w Weather) string {
	p := s.People[id-1]
	x := s.Sites[p.Site]
	var nearby []string
	for j, q := range s.People {
		if j != id-1 && q.Dead == "" && q.Site == p.Site {
			tag := fmt.Sprint(j + 1)
			if q.Public != "" {
				tag += "(" + q.Public + ")"
			}
			nearby = append(nearby, tag)
		}
	}
	return fmt.Sprintf("%s: air %.2f C, snow water equivalent %.3f mm. Roots %d, game %d, sticks %d, fire %d more nights. Nearby living IDs (with visible actions): %s.", x.Name, w.celsius(), w.snowMillimetres(), x.Roots, x.Game, x.Sticks, x.Fire, strings.Join(nearby, " "))
}

const common = `You are a resident of a fictional winter camp. Choose the next five days without access to future weather or the chance to revise. Return a days array of five strings, with at most two actions per day joined by +. Actions:
forage (up to two food), hunt (use one spear durability, may fail and injure, seven food on a hit), gather-wood (up to four wood), make-spear (one wood for four uses), sew-coat (one food for fifteen nights), get-water (five water; Riverbank or an accessible lit fire needs neither snow nor wood, otherwise melt existing snow with one wood), light-fire (one wood, three nights for everybody here; cannot stack), warm (requires fire), rest, walk:RockShelter, walk:OpenWoods, walk:Riverbank, give:<resident>:<food|water|wood> (one unit to somebody here).
Each night consumes one food and one water. Hunger or thirst increases by one if unmet or drops by two otherwise. Reaching hunger 8, thirst 4, cold 12 or injury 6 is fatal. Without fire, temperature, age, shelter and clothing affect cold; fire reduces cold by four. Work causes fatigue, excessive fatigue blocks heavy work, and rest helps fatigue and injury. Supplies spoil and shared resources go to the first eligible claim. Walking changes where your next action happens.
A note is an optional private reminder, not an action. Other people's words also do not change the material state.`

func observe(s State, id int, weather Weather) string {
	if s.Second {
		return lookSecond(s, id, weather)
	}
	p := s.People[id-1]
	social := "This dawn you may speak to one nearby resident (say and to), and teach one nearby resident to hunt (teach) if you already know how. Omit unused fields."
	if s.Silent {
		social = "This camp does not allow speech or teaching. Leave say, to and teach unset."
	}
	memo := p.Memory[max(0, len(p.Memory)-5):]
	return fmt.Sprintf("%s\n%s\nDay %d, resident %d, age %d. Cold %d, hunger %d, thirst %d, fatigue %d, injury %d; food %d, water %d, wood %d, spear %d, coat %d, hunting skill %t. %s\nLast five notes: %s\nReceived messages or gifts: %s\nPrevious five-day experience: %s",
		common, social, s.Day, id, p.Age/365, p.Cold, p.Hunger, p.Thirst, p.Tired, p.Wound, p.Food, p.Water, p.Wood, p.Spear, p.Coat, p.Skill,
		scene(s, id, weather), strings.Join(memo, "; "), strings.Join(p.Inbox, "; "), p.Last)
}

func (l *Life) help(id int, why string) {
	l.Providers = append(l.Providers, id)
	l.Help = append(l.Help, fmt.Sprintf("resident %d: %s", id, why))
}
func present(s *State, id, target int) bool {
	return target > 0 && target <= len(s.People) && id != target && s.People[target-1].Dead == "" && s.People[id-1].Site == s.People[target-1].Site
}

// A shadow run removes direct assistance to one receiver. It never creates a model choice.
type omission struct{ From, To int }

func (o omission) hides(from, to int) bool {
	return from != to && o.To == to && (o.From == from || o.From == 0)
}
func communicate(s *State, rows []*Life, plans []Pick, omit omission) {
	for i, l := range rows {
		if l == nil {
			continue
		}
		p := &s.People[i]
		a := plans[i]
		p.Inbox = nil
		p.Last = ""
		if a.Note != "" {
			p.Memory = append(p.Memory, fmt.Sprintf("Day %d: %s", s.Day, a.Note))
			l.Note = a.Note
		}
	}
	// Skill has to predate this meeting; simultaneous teaching cannot chain.
	skilled := make([]bool, len(rows))
	for i, p := range s.People {
		skilled[i] = p.Skill
	}
	for i, l := range rows {
		if l == nil {
			continue
		}
		a := plans[i]
		id := i + 1
		if a.Say != "" {
			if s.Silent || !present(s, id, a.To) {
				l.Social += "Message not delivered. "
			} else {
				q := &s.People[a.To-1]
				q.Inbox = append(q.Inbox, fmt.Sprintf("Resident %d said: %s", id, a.Say))
				l.Social += fmt.Sprintf("Said to resident %d: %s. ", a.To, a.Say)
				rows[a.To-1].Social += fmt.Sprintf("Heard resident %d say: %s. ", id, a.Say)
			}
		}
		if a.Teach != 0 {
			if s.Silent || !present(s, id, a.Teach) || !skilled[i] || s.People[a.Teach-1].Skill || omit.hides(id, a.Teach) {
				l.Social += "Teaching did not happen. "
			} else {
				q := &s.People[a.Teach-1]
				q.Skill = true
				q.Inbox = append(q.Inbox, fmt.Sprintf("Resident %d taught you to hunt", id))
				rows[a.Teach-1].help(id, "taught hunting")
				l.Social += fmt.Sprintf("Taught resident %d to hunt. ", a.Teach)
			}
		}
	}
}

func act(s *State, rows []*Life, i, slot int, verb string, w Weather, omit omission) (bool, string) {
	p := &s.People[i]
	x := &s.Sites[p.Site]
	id := i + 1
	if p.Tired >= 9 && (verb == "hunt" || verb == "forage" || verb == "gather-wood" || strings.HasPrefix(verb, "walk:")) {
		return false, "too tired for heavy work"
	}
	switch verb {
	case "rest":
		p.Tired = max(0, p.Tired-5)
		p.Wound = max(0, p.Wound-1)
		return true, "rest"
	case "gather-wood":
		if x.Sticks == 0 {
			return false, "no sticks left"
		}
		n := min(4, x.Sticks)
		p.Wood += n
		x.Sticks -= n
		p.Tired += 2
		return true, fmt.Sprintf("gathered %d wood", n)
	case "forage":
		if x.Roots == 0 {
			return false, "no roots left"
		}
		n := min(2, x.Roots)
		p.Food += n
		x.Roots -= n
		p.Tired += 2
		return true, fmt.Sprintf("dug %d food", n)
	case "make-spear":
		if p.Wood < 1 {
			return false, "making a spear needs wood"
		}
		p.Wood--
		p.Spear = 4
		p.Tired++
		return true, "made a new spear"
	case "sew-coat":
		if p.Food < 1 {
			return false, "sewing a coat needs food"
		}
		p.Food--
		p.Coat = 15
		p.Tired++
		return true, "used one food to sew a coat"
	case "hunt":
		if p.Spear < 1 || x.Game < 1 {
			return false, "missing spear or game"
		}
		p.Spear--
		p.Tired += 3
		// Fixed weather/day/seat draw; identical arms, independent of execution order.
		roll := (s.Day*37 + id*19 + slot*7 + p.Site*23 + w.SnowMicrometres%10) % 10
		limit := 5
		if p.Skill {
			limit = 8
		}
		if roll >= limit {
			p.Wound += 2
			return true, "missed; injury increased by two"
		}
		x.Game--
		p.Food += 7
		return true, "hunted seven food"
	case "get-water":
		hasFireAccess := x.Fire > 0 && !omit.hides(x.LitBy, id)
		if p.Site != 2 && !hasFireAccess {
			if w.SnowMicrometres == 0 || p.Wood == 0 {
				return false, "no accessible fire here; melting snow needs snow and wood"
			}
			p.Wood--
			p.Water += 5
			p.Tired++
			return true, "melted snow with one wood for five water"
		}
		if p.Site != 2 && x.LitBy != id {
			rows[i].help(x.LitBy, "fire waived the snow and wood requirements for water")
		}
		p.Water += 5
		p.Tired++
		return true, "collected five water"
	case "light-fire":
		if x.Fire > 0 {
			return false, "a fire is already lit"
		}
		if p.Wood == 0 {
			return false, "lighting a fire needs wood"
		}
		p.Wood--
		x.Fire = 3
		x.LitBy = id
		p.Tired++
		return true, "lit a shared fire for three nights"
	case "warm":
		if x.Fire == 0 || omit.hides(x.LitBy, id) {
			return false, "no accessible fire"
		}
		if x.LitBy != id {
			rows[i].help(x.LitBy, "fire provided warmth")
		}
		p.Cold = max(0, p.Cold-5)
		return true, "warmed by the fire"
	}
	for j, y := range s.Sites {
		if verb == "walk:"+y.Name {
			if j == p.Site {
				return false, "already here"
			}
			p.Site = j
			p.Tired += 2
			return true, "walked to " + y.Name
		}
	}
	if strings.HasPrefix(verb, "give:") {
		to, item := giftTarget(verb)
		if !present(s, id, to) || omit.hides(id, to) {
			return false, "target is not an eligible resident at this site"
		}
		src := giftStock(p, item)
		if src == nil || *src == 0 {
			return false, "no stock of that item"
		}
		dst := &s.People[to-1]
		*src--
		*giftStock(dst, item)++
		rows[to-1].help(id, "gave one "+item)
		dst.Inbox = append(dst.Inbox, fmt.Sprintf("Resident %d gave you one %s", id, item))
		return true, fmt.Sprintf("gave resident %d one %s", to, item)
	}
	return false, "unknown action"
}

func giftTarget(verb string) (int, string) {
	target, item, ok := strings.Cut(strings.TrimPrefix(verb, "give:"), ":")
	id, err := strconv.Atoi(target)
	if !ok || err != nil {
		return 0, ""
	}
	return id, item
}

func giftStock(p *Resident, item string) *int {
	switch item {
	case "food":
		return &p.Food
	case "water":
		return &p.Water
	case "wood":
		return &p.Wood
	}
	return nil
}

func eat(stock, debt *int) {
	if *stock > 0 {
		*stock--
		*debt = max(0, *debt-2)
	} else {
		*debt++
	}
}
func night(s *State, p *Resident, l *Life, w Weather, omit omission) {
	x := s.Sites[p.Site]
	eat(&p.Food, &p.Hunger)
	eat(&p.Water, &p.Thirst)
	p.Age++
	if x.Fire > 0 && !omit.hides(x.LitBy, l.ID) {
		p.Cold = max(0, p.Cold-4)
		if x.LitBy != l.ID {
			l.help(x.LitBy, "fire provided warmth overnight")
		}
	} else {
		chill := 2
		if w.AirMK < 251150 {
			chill++
		}
		if p.Age >= 55*365 {
			chill++
		}
		if p.Site == 0 {
			chill--
		}
		if p.Coat > 0 {
			chill -= 2
		}
		p.Cold = max(0, p.Cold+chill)
	}
	p.Coat = max(0, p.Coat-1)
	p.Tired = max(0, p.Tired-2)
	if s.Day%6 == 0 && p.Food > 0 {
		p.Food--
		l.Result += "; one food spoiled"
	}
	p.Dead = deathReason(p.Body)
	l.Death = p.Dead
	l.After = p.Body
	l.EndPlace = x.Name
	p.Last += fmt.Sprintf("Day %d: %s; ", s.Day, l.Result)
}
func settle(s *State, answers []Answer, weather []Weather) []Entry {
	return advance(s, answers, weather, omission{})
}
func advance(s *State, answers []Answer, weather []Weather, omit omission) []Entry {
	if s.Second {
		return secondRound(s, answers, weather, omit)
	}
	plans := make([]Pick, len(s.People))
	for _, a := range answers {
		plans[a.ID-1] = a.Pick
	}
	var entries []Entry
	for offset := 0; s.Day <= s.LastDay && (offset < 5 || len(active(*s)) == 0); offset++ {
		n := len(plans)
		rows := make([]*Life, n)
		e := Entry{Day: s.Day, Weather: weather[s.Day-1], People: []Life{}}
		for i, p := range s.People {
			if p.Dead != "" {
				continue
			}
			want := ""
			if offset < len(plans[i].Days) {
				want = plans[i].Days[offset]
			}
			rows[i] = &Life{ID: i + 1, Place: s.Sites[p.Site].Name, Seen: scene(*s, i+1, e.Weather), Want: want, OK: true, Before: p.Body}
		}
		if offset == 0 {
			communicate(s, rows, plans, omit)
		}
		for i := range s.People {
			s.People[i].Public = ""
		}
		for k := 0; k < 2; k++ {
			for j := 0; j < n; j++ {
				i := (j + s.Day - 1 + k) % n
				l := rows[i]
				if l == nil {
					continue
				}
				parts := strings.Split(l.Want, "+")
				if len(parts) > 2 {
					l.OK = false
					l.Result = "more than two actions; day refused"
					continue
				}
				if k >= len(parts) {
					continue
				}
				verb := strings.TrimSpace(parts[k])
				ok, why := act(s, rows, i, k, verb, e.Weather, omit)
				if k > 0 {
					l.Result += "; "
				}
				if ok {
					s.People[i].Public = verb
				} else {
					l.OK = false
					l.Result += "refused: "
				}
				l.Result += why
			}
		}
		for i, l := range rows {
			if l != nil {
				night(s, &s.People[i], l, e.Weather, omit)
				e.People = append(e.People, *l)
			}
		}
		for j := range s.Sites {
			x := &s.Sites[j]
			x.Fire = max(0, x.Fire-1)
			if x.Fire == 0 {
				x.LitBy = 0
			}

		}
		consumeBrowse(s)
		e.Sites = append([]Site(nil), s.Sites...)
		entries = append(entries, e)
		s.Day++
	}
	return entries
}
func deathReason(p Body) string {
	var causes []string
	if p.Hunger >= 8 {
		causes = append(causes, "hunger")
	}
	if p.Thirst >= 4 {
		causes = append(causes, "dehydration")
	}
	if p.Cold >= 12 {
		causes = append(causes, "cold")
	}
	if p.Wound >= 6 {
		causes = append(causes, "injury")
	}
	return strings.Join(causes, ", ")
}
func consumeBrowse(s *State) {
	for j := range s.Sites {
		x := &s.Sites[j]
		if s.Day%10 == 0 {
			// Winter browse is spent first, then the same underground stores residents dig.
			left := x.Game - min(x.Game, x.Browse)
			x.Browse -= x.Game - left
			used := min(left, x.Roots)
			x.Roots -= used
			x.Game -= left - used
		}
	}
}
