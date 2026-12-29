package star

import (
	"fmt"
	"math"
)

const Steps = 100
const EndMyr = 4570.
const secondMyr = 1e6 * 365.25 * 86400

type Config struct{ Y, Z, Alpha float64 }

func Initial(c Config) (State, error)    { return initial(c, false) }
func InitialSF3(c Config) (State, error) { return initial(c, true) }
func initial(c Config, current bool) (State, error) {
	if !(c.Y > .2 && c.Y < .34 && c.Z >= .01 && c.Z <= .02 && c.Alpha > 1 && c.Alpha < 3) {
		return State{}, fmt.Errorf("outside solar fit domain: need 0.20<Y<0.34, 0.01≤Z≤0.02, 1<alpha<3")
	}
	s := seed(c)
	s.SF3 = current
	err := s.relax()
	return s, err
}

func (s *State) ratesAt(i int) local {
	l := s.Grid[max(0, i-1)].F
	return s.layer(i, l, s.Grid[i].F)
}

func (s *State) advance(dt float64, cno bool) error {
	if cno != s.CNO {
		s.CNO = cno
		if err := s.relax(); err != nil {
			return err
		}
	}
	var pred [cells]float64
	for i := range s.Grid {
		pred[i] = s.ratesAt(i).burned * (dt * secondMyr)
	}
	for i := range s.Grid {
		s.Grid[i].X -= pred[i]
	}
	if err := s.relax(); err != nil {
		return err
	}
	for i := range s.Grid {
		s.Grid[i].X += .5 * (pred[i] - s.ratesAt(i).burned*(dt*secondMyr))
	}
	base := s.mix()
	s.settle(dt, base)
	s.AgeMyr = math.Round((s.AgeMyr+dt)*1e8) / 1e8
	return s.relax()
}

// Advance evolves the next 45.7 Myr. Switching the CN bottleneck off
// changes the subsequent equilibrium, not the state at the common cut.
func (s *State) Advance(step int, cno bool) error {
	if step < 1 || step > Steps || math.Abs(s.AgeMyr-float64(step-1)*EndMyr/Steps) > 1e-6 || (!s.CNO && cno) {
		return fmt.Errorf("invalid stellar step %d at %.8g Myr; resume from the last committed cut", step, s.AgeMyr)
	}
	return s.advance(EndMyr/Steps, cno)
}
