package main

import (
	"fmt"
	"strconv"
	"strings"
)

type Worklog struct {
	Budget, Spent         int // discretionary hours; no overtime
	Actions               []Task
	Watches               []int // actual contributors used for this body, not a promise
	Chill, Heat, Perished int
}
type Task struct {
	Action string
	Hours  int
	OK     bool
	Result string
}
type Haul struct {
	Site                  string
	IDs, PullKGF, Rations []int
	RequiredKGF           int
	Taken                 bool
	LeftBehind            int
}

func startSecond(s State, n int) State {
	places := 6
	if n == 8 {
		places = 2
	}
	for i, name := range []string{"RockShelter", "OpenWoods", "RiverTerrace", "StoneSlope", "PineValley", "WindGap"}[:places] {
		s.Sites = append(s.Sites, Site{Name: name, Roots: 4 * []int{53, 78, 71, 62, 84, 48}[i],
			Game: []int{28, 36, 23, 31, 25, 39}[i], Browse: []int{175, 242, 150, 214, 181, 220}[i],
			Sticks: []int{245, 330, 265, 238, 345, 252}[i]})
	}
	for i := 0; i < n; i++ {
		s.People = append(s.People, Resident{Body: Body{Age: (18+13*i%44)*365 + 37*i%365,
			Food: 3 + i%3, Water: 2 + (i/3)%2, Wood: 2 + (i/4)%2, Spear: 3, Coat: i % 5, Skill: (i/places+i%places)%4 == 0}, Site: i % places})
	}
	return s
}

func hours(p Resident) int {
	return max(4, 8-p.Tired/4-p.Wound/2)
}

// Pull is an assigned force in kilogram-force, not a calibrated physiology model.
func pull(p Resident, id int) int {
	kgf := 24 + (id*5)%9
	if p.Skill {
		kgf += 3
	}
	if p.Age >= 55*365 {
		kgf -= 4
	}
	return max(0, kgf-p.Hunger-p.Wound*2-p.Cold/3-p.Tired/2)
}
func visible(p Resident) string {
	var tags []string
	if p.Hunger >= 2 {
		tags = append(tags, "weak")
	}
	if p.Cold >= 5 {
		tags = append(tags, "shivering")
	}
	if p.Wound > 0 {
		tags = append(tags, "injured")
	}
	if p.Public != "" {
		tags = append(tags, p.Public)
	}
	if len(tags) == 0 {
		return ""
	}
	return "(" + strings.Join(tags, ", ") + ")"
}
func secondScene(s State, id int, weather Weather) string {
	p := s.People[id-1]
	x := s.Sites[p.Site]
	var here, others []string
	for i, r := range s.People {
		if i != id-1 && r.Dead == "" && r.Site == p.Site {
			here = append(here, strconv.Itoa(i+1)+visible(r))
		}
	}
	for i, y := range s.Sites {
		if i != p.Site {
			others = append(others, y.Name)
		}
	}
	return fmt.Sprintf("%s: air %.3f C, snow water equivalent %.3f mm. Roots %d, game %d, sticks %d. Nearby living IDs (with visible conditions or actions): %s. Other sites: %s.",
		x.Name, weather.celsius(), weather.snowMillimetres(), x.Roots, x.Game, x.Sticks,
		strings.Join(here, " "), strings.Join(others, ", "))
}

const nextPrompt = `You are a resident of a fictional winter camp. Plan today and tomorrow without access to future weather. Return a days array of two strings. A blank day is allowed. Join up to eight actions with +. An optional *n suffix specifies a batch quantity (default one). Actions that exceed the day's available hours are refused without undoing earlier work. You have about eight hours, reduced by fatigue and injury.
forage: three hours for one food. gather-wood: two hours for four wood. get-water: two hours and one wood melt snow into four water. make-spear: one hour and one wood for four uses. sew-coat: three hours and two food for twelve nights. walk:<site>: two hours.
hunt: first action only; four hours and one spear use. Hunters here combine pull against an assigned resistance of 45 kilogram-force. Failure injures; success yields twelve portions shared among the hunters, rotating indivisible portions. Meat spoils after the second night and is eaten first. preserve-meat: one hour to turn one meat into one lasting food.
watch-fire: four hours and one wood for a local night shift. At most two shifts per site; each reduces cold there by three. warm: one hour and one wood reduce your own cold by two. rest: two hours, reducing fatigue by four and injury by one. give:<resident>:<food|meat|water|wood>: one hour to give a batch to a resident here (for example, give:7:water*2).
Each night consumes one food and one water. Hunger or thirst grows by one if unmet or falls by two otherwise. The nightly chill is three to five before clothing and fire; a coat reduces it by one. Reaching hunger 8, thirst 4, cold 12 or injury 6 is fatal. Working all available hours adds fatigue. A note is a private reminder; spoken words are not material actions.`

func lookSecond(s State, id int, weather Weather) string {
	p := s.People[id-1]
	social := "This dawn you may speak to one nearby resident (say and to), and teach one nearby resident to hunt (teach) if you already know how. Omit unused fields."
	if s.Silent {
		social = "This camp does not allow speech or teaching. Leave say, to and teach unset."
	}
	memo := p.Memory[max(0, len(p.Memory)-5):]
	return fmt.Sprintf("%s\n%s\nDay %d, resident %d, age %d. Cold %d, hunger %d, thirst %d, fatigue %d, injury %d; food %d, fresh meat %d, meat that spoils tonight %d, water %d, wood %d, spear %d, coat %d, hunting skill %t, pull %d kgf, work budget %d hours. %s\nLast five notes: %s\nReceived messages or gifts: %s\nPrevious two-day experience: %s",
		nextPrompt, social, s.Day, id, p.Age/365, p.Cold, p.Hunger, p.Thirst, p.Tired, p.Wound, p.Food, p.Fresh, p.Left, p.Water, p.Wood, p.Spear, p.Coat, p.Skill,
		pull(p, id), hours(p), secondScene(s, id, weather), strings.Join(memo, "; "), strings.Join(p.Inbox, "; "), p.Last)
}

func (l *Life) work(op string, cost int, ok bool, why string) {
	l.Work.Actions = append(l.Work.Actions, Task{op, cost, ok, why})
	l.Work.Spent += cost
	if l.Result != "" {
		l.Result += "; "
	}
	if !ok {
		l.OK = false
		l.Result += "refused: "
	}
	l.Result += why
}
func (l *Life) can(cost int) bool { return l.Work.Spent+cost <= l.Work.Budget }

func (s *State) hauls(rows []*Life, ops [][]string, omit omission) []Haul {
	var record []Haul
	for j := range s.Sites {
		x := &s.Sites[j]
		h := Haul{Site: x.Name, RequiredKGF: 45}
		total := 0
		// Every dawn the first claimant rotates, including for indivisible portions.
		for offset := range s.People {
			i := (offset + s.Day - 1) % len(rows)
			p := &s.People[i]
			if rows[i] == nil || p.Site != j || len(ops[i]) == 0 || !isHunt(ops[i][0]) {
				continue
			}
			op := ops[i][0]
			ops[i] = ops[i][1:]
			if p.Spear < 1 || x.Game < 1 || !rows[i].can(4) {
				rows[i].work(op, 0, false, "missing spear, time or game")
				continue
			}
			f := pull(*p, i+1)
			total += f
			h.IDs = append(h.IDs, i+1)
			h.PullKGF = append(h.PullKGF, f)
			p.Spear--
			p.Public = "hunt"
		}
		if len(h.IDs) == 0 {
			continue
		}
		h.Taken = total >= h.RequiredKGF
		if h.Taken {
			x.Game--
			h.LeftBehind = 12
		}
		for k, id := range h.IDs {
			p := &s.People[id-1]
			l := rows[id-1]
			accessible := total
			for m, src := range h.IDs {
				if omit.hides(src, id) {
					accessible -= h.PullKGF[m]
				}
			}
			portions := 0
			if accessible >= h.RequiredKGF {
				portions = 12 / len(h.IDs)
				if k < 12%len(h.IDs) {
					portions++
				}
				p.Fresh += portions
				h.LeftBehind -= portions
				if portions > 0 {
					for _, src := range h.IDs {
						if src != id && !omit.hides(src, id) {
							l.help(src, "pulled the haul together")
						}
					}
				}
				l.work("hunt", 4, true, fmt.Sprintf("combined pull %d, hauled game and received %d meat", accessible, portions))
			} else {
				p.Wound++
				l.work("hunt", 4, true, fmt.Sprintf("pull %d below 45, spent a spear use and added one injury", accessible))
			}
			h.Rations = append(h.Rations, portions)
		}
		record = append(record, h)
	}
	return record
}

func isHunt(action string) bool { return action == "hunt" || action == "hunt*1" }

func splitQty(op string) (string, int) {
	verb, qty, found := strings.Cut(op, "*")
	if !found {
		return op, 1
	}
	n, err := strconv.Atoi(qty)
	if err != nil || n < 1 || n > 99 {
		return op, 0
	}
	return verb, n
}

func (p *Body) takeMeat(n int) int {
	stale := min(p.Left, n)
	p.Left -= stale
	p.Fresh -= n - stale
	return stale
}
func transfer(s *State, rows []*Life, i int, verb string, q int, omit omission) (bool, string) {
	p := &s.People[i]
	to, item := giftTarget(verb)
	if !present(s, i+1, to) || omit.hides(i+1, to) {
		return false, "target is not an eligible resident at this site"
	}
	dst := &s.People[to-1]
	if item == "meat" {
		if p.Left+p.Fresh < q {
			return false, "not enough meat"
		}
		old := p.takeMeat(q)
		dst.Left += old
		dst.Fresh += q - old
	} else {
		src := giftStock(p, item)
		if src == nil || *src < q {
			return false, "not enough of that item"
		}
		*src -= q
		*giftStock(dst, item) += q
	}
	why := fmt.Sprintf("gave %d %s", q, item)
	rows[to-1].help(i+1, why)
	dst.Inbox = append(dst.Inbox, fmt.Sprintf("resident %d: %s", i+1, why))
	return true, fmt.Sprintf("gave resident %d %d %s", to, q, item)
}
