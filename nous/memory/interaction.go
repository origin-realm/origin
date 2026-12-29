package memory

import "math"

// Interaction keeps three competing explanations: one cue, a two-cue
// partition, or a three-cue partition. The latter two start with no opinions
// about any cell. All of their opinions come from witnessed outcomes.
// The zero value is ready to use. A world owns one Interaction and serializes
// Witness with other calls; Predict neither learns nor advances a clock.
// For wide inputs, it samples cues and subsets within fixed state budgets.
type Interaction struct {
	width   int
	single  Adaptive
	joint   [2]interactionPartitions
	prior   [3]float64
	weights [3]float64
}

const (
	interactionMaxCues     = 512
	interactionMaxPairs    = 16384
	interactionMaxTriples  = 2048
	interactionTripleWidth = 40
	interactionActive      = 20
	interactionFamilyShare = 0.035
	interactionSubsetShare = 0.012
	interactionCellKeep    = float32(0.94)
	interactionNoise       = 0.10
	interactionRange       = 0.5 - interactionNoise
	interactionScale       = 1e12
)

// NewInteraction creates an empty interaction memory.
func NewInteraction() *Interaction { return &Interaction{} }

// Predict reads advice without learning, including when it suggests a probe.
func (c *Interaction) Predict(cues []bool) Advice {
	if len(c.single.factors) == 0 || len(cues) != c.width {
		return Advice{Risk: 0.5}
	}
	var buffer [interactionMaxCues]bool
	input := interactionInputs(cues, &buffer)
	single := c.single.mass(input, nil)
	risks := [3]float64{single.risk()}
	for i := range c.joint {
		risks[i+1] = c.joint[i].risk(input, risks[0], false)
	}
	risk := interactionMix(c.weights, risks)
	advice := Advice{
		Risk:     risk,
		Harmful:  risk > 0.5,
		Decisive: risk >= adaptiveDecisiveRisk || risk <= 1-adaptiveDecisiveRisk,
	}
	if advice.Harmful {
		weights := c.updateWeights(risks, false)
		harmless := c.single.condition(single, false)
		future := [3]float64{c.single.mass(input, &harmless).risk()}
		for i := range c.joint {
			future[i+1] = c.joint[i].risk(input, future[0], true)
		}
		advice.Probe = interactionMix(weights, future) <= 0.5
	}
	return advice
}

// Witness learns only from a completed attempt. The first witness sets the
// input width; later witnesses of any other width are ignored.
func (c *Interaction) Witness(cues []bool, harmful bool) {
	if len(c.single.factors) == 0 {
		c.init(len(cues))
	}
	if len(cues) != c.width {
		return
	}
	var buffer [interactionMaxCues]bool
	input := interactionInputs(cues, &buffer)
	risks := [3]float64{0.5}
	if len(c.single.factors) != 0 {
		risks[0] = c.single.mass(input, nil).risk()
	}
	c.single.Witness(input, harmful)
	for i := range c.joint {
		risks[i+1] = c.joint[i].risk(input, risks[0], false)
		c.joint[i].witness(input, harmful)
	}
	c.weights = c.updateWeights(risks, harmful)
}

func (c *Interaction) init(width int) {
	c.width = width
	known := min(width, interactionMaxCues)
	c.prior[0] = 1
	if known >= 2 {
		c.joint[0].init(known, 2, interactionMaxPairs)
		c.prior[1] = 0.16
		c.prior[0] -= c.prior[1]
	}
	if known >= 3 && known <= interactionTripleWidth {
		c.joint[1].init(known, 3, interactionMaxTriples)
		c.prior[2] = 0.04
		c.prior[0] -= c.prior[2]
	}
	c.weights = c.prior
}

func interactionInputs(cues []bool, buffer *[interactionMaxCues]bool) []bool {
	if len(cues) <= len(buffer) {
		return cues
	}
	stride, remainder := len(cues)/len(buffer), len(cues)%len(buffer)
	for i := range buffer {
		buffer[i] = cues[i*stride+i*remainder/len(buffer)]
	}
	return buffer[:]
}

func (c *Interaction) updateWeights(risk [3]float64, harmful bool) [3]float64 {
	likelihoods := c.weights
	total := 0.0
	for i := range likelihoods {
		likelihoods[i] *= interactionLikelihood(risk[i], harmful)
		total += likelihoods[i]
	}
	for i := range likelihoods {
		likelihoods[i] = interactionShare(likelihoods[i], total, c.prior[i], interactionFamilyShare)
	}
	return likelihoods
}

func interactionShare(mass, total, prior, share float64) float64 {
	return float64((1-share)*(mass/total)) + share*prior
}

func interactionLikelihood(risk float64, harmful bool) float64 {
	if harmful {
		return risk
	}
	return 1 - risk
}

func interactionMix(weights, risks [3]float64) float64 {
	var risk float64
	for i, weight := range weights {
		risk += float64(weight * risks[i])
	}
	return interactionRounded(risk)
}

func interactionRounded(risk float64) float64 {
	return math.Round(risk*interactionScale) / interactionScale
}

const interactionNoThirdCue = ^uint16(0)

type interactionPartitionKey struct{ first, second, third uint16 }

// Each subset competes on its probability before seeing the outcome. We
// share a little mass so a subset can recover after ceasing to explain data.
// The most supported subsets alone vote, and only with evidence that each
// of their cues is needed. Uncovered mass and unsupported cells back off to
// the single-cue lane. Membership and weights take one witness to take
// effect, so the next vote is cheaply forecastable even if the new evidence
// would change who wins the screening round.
type interactionPartitions struct {
	order   uint
	keys    []interactionPartitionKey
	weights []float64
	cells   []float32
	signs   []interactionCellSigns
	prior   float64
	active  interactionPortfolio
	next    interactionPortfolio
}

type interactionPortfolioEntry struct {
	index  int
	weight float64
}

type interactionCellSigns struct{ harmful, harmless uint8 }

func (s interactionCellSigns) with(offset int, cell float32) interactionCellSigns {
	bit := uint8(1 << offset)
	s.harmful &^= bit
	s.harmless &^= bit
	if cell > 0.5 {
		s.harmful |= bit
	}
	if cell < -0.5 {
		s.harmless |= bit
	}
	return s
}

func (s interactionCellSigns) requiresEveryCue(order uint) bool {
	// For each split axis, look for two supported cells sharing all the
	// other inputs and disagreeing on outcome. Without this contrast the
	// current labels have not required the extra cue on that axis.
	return s.contrast(1, 0x55) && s.contrast(2, 0x33) && (order == 2 || s.contrast(4, 0x0f))
}

func (s interactionCellSigns) contrast(stride uint, low uint8) bool {
	return (((s.harmful>>stride)&s.harmless)|((s.harmless>>stride)&s.harmful))&low != 0
}

type interactionPortfolio struct {
	entries [interactionActive]interactionPortfolioEntry
	length  int
}

func (p *interactionPortfolio) include(index int, weight float64) {
	end := p.length
	if end == len(p.entries) {
		if weight <= p.entries[end-1].weight {
			return
		}
		end--
	} else {
		p.length++
	}
	for end > 0 && weight > p.entries[end-1].weight {
		p.entries[end] = p.entries[end-1]
		end--
	}
	p.entries[end] = interactionPortfolioEntry{index: index, weight: weight}
}

func (p *interactionPartitions) init(width, order, limit int) {
	total := width * (width - 1) / 2
	if order == 3 {
		total = total * (width - 2) / 3
	}
	slots := min(total, limit)
	p.order = uint(order)
	p.keys = make([]interactionPartitionKey, 0, slots)
	ordinal := 0
	for i := 0; i < width; i++ {
		for j := i + 1; j < width; j++ {
			if order == 2 {
				p.add(ordinal, total, slots, interactionPartitionKey{uint16(i), uint16(j), interactionNoThirdCue})
				ordinal++
				continue
			}
			for k := j + 1; k < width; k++ {
				p.add(ordinal, total, slots, interactionPartitionKey{uint16(i), uint16(j), uint16(k)})
				ordinal++
			}
		}
	}
	p.weights = make([]float64, slots)
	p.cells = make([]float32, slots<<p.order)
	p.signs = make([]interactionCellSigns, slots)
	p.prior = 1 / float64(slots)
	for i := range p.weights {
		p.weights[i] = p.prior
	}
}

func (p *interactionPartitions) add(ordinal, total, slots int, key interactionPartitionKey) {
	// When exhaustive enumeration does not fit, cover the entire ordered
	// range with a deterministic budget, instead of taking a prefix.
	if len(p.keys) < slots && int64(ordinal) == int64(2*len(p.keys)+1)*int64(total)/int64(2*slots) {
		p.keys = append(p.keys, key)
	}
}

func (key interactionPartitionKey) cell(cues []bool) int {
	index := 0
	if cues[key.first] {
		index = 1
	}
	if cues[key.second] {
		index += 2
	}
	if key.third != interactionNoThirdCue && cues[key.third] {
		index += 4
	}
	return index
}

func interactionCellRisk(cell float32) float64 { return 0.5 + interactionRange*float64(cell) }

func interactionCellUpdate(cell, signal float32) float32 {
	// With emission probabilities .9 and .1, a likelihood update of a
	// centered binary posterior is (cell+signal)/(1+cell*signal).
	// A symmetric transition then takes interactionCellKeep of the signed mass.
	return interactionCellKeep * ((cell + signal) / (1 + float32(cell*signal)))
}

func (p *interactionPartitions) risk(cues []bool, backoff float64, afterHarmless bool) float64 {
	portfolio := &p.active
	if afterHarmless {
		portfolio = &p.next
	}
	risk := backoff
	for _, entry := range portfolio.entries[:portfolio.length] {
		i := entry.index
		offset := p.keys[i].cell(cues)
		cell := p.cells[(i<<p.order)+offset]
		signs := p.signs[i]
		if afterHarmless {
			cell = interactionCellUpdate(cell, -2*interactionRange)
			signs = signs.with(offset, cell)
		}
		if (signs.harmful|signs.harmless)&(1<<offset) == 0 || !signs.requiresEveryCue(p.order) {
			continue
		}
		risk += float64(entry.weight * (interactionCellRisk(cell) - backoff))
	}
	return risk
}

func (p *interactionPartitions) witness(cues []bool, harmful bool) {
	if len(p.keys) == 0 {
		return
	}
	signal := float32(-2 * interactionRange)
	if harmful {
		signal = -signal
	}
	var total float64
	for i, key := range p.keys {
		offset := key.cell(cues)
		index := (i << p.order) + offset
		cell := p.cells[index]
		p.weights[i] *= interactionLikelihood(interactionCellRisk(cell), harmful)
		total += p.weights[i]
		cell = interactionCellUpdate(cell, signal)
		p.cells[index] = cell
		p.signs[i] = p.signs[i].with(offset, cell)
	}
	p.active = p.next
	p.next.length = 0
	normalize := (1 - interactionSubsetShare) / total
	share := interactionSubsetShare * p.prior
	for i, weight := range p.weights {
		posterior := float64(weight*normalize) + share
		p.weights[i] = posterior
		p.next.include(i, posterior)
	}
}
