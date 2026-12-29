package n2grid

import "math/bits"

type result struct {
	peak         uint64
	first, count int
}
type span struct{ index, delta int }
type sparse [4]span

func shifts(p pair) sparse {
	return sparse{{p[0].j, -p[0].s}, {p[0].i, p[0].s}, {p[1].j, -p[1].s}, {p[1].i, p[1].s}}
}

func (p pair) valid(x []int) bool {
	// The second move is legal on the intermediate vector, not necessarily on x.
	for n, u := range p {
		if u.i < 0 || u.j < 0 || u.i >= len(x) || u.j >= len(x) || u.i == u.j || u.s < 1 || u.s > transferHeight {
			return false
		}
		from, to := x[u.j], x[u.i]
		if n == 1 {
			a := p[0]
			if u.j == a.j {
				from -= a.s
			}
			if u.j == a.i {
				from += a.s
			}
			if u.i == a.j {
				to -= a.s
			}
			if u.i == a.i {
				to += a.s
			}
		}
		if from < u.s || transferHeight-to < u.s {
			return false
		}
	}
	return true
}

func (r *result) put(k int, v uint64) {
	if r.count == 0 || v > r.peak {
		*r = result{v, k, 1}
	} else if v == r.peak {
		r.count++
		r.first = min(k, r.first)
	}
}

// Arithmetic in Z/(2^64) is exact here: compare only final coefficients,
// never a partially modified vector. A final coefficient cannot wrap.

func twice(x []int, m move, k int) int64 { return 2 * int64(m.s) * int64(at(x, k-m.i)-at(x, k-m.j)) }
func exactRow(x []int, c []uint64, p pair, k int) uint64 {
	z := c[k] + uint64(twice(x, p[0], k)+twice(x, p[1], k))
	d := shifts(p)
	for _, u := range d {
		for _, v := range d {
			if u.index+v.index == k {
				z += uint64(int64(u.delta) * int64(v.delta))
			}
		}
	}
	return z
}

func lowerBound(x []int, c []uint64, ps []pair, w *TwoStepWork) uint64 {
	// Actual evaluations, never a claimed peak. Any nonempty set gives a valid floor.
	var points []int
	for k, v := range c {
		if len(points) == 8 && v <= c[points[len(points)-1]] {
			continue
		}
		j := len(points)
		points = append(points, k)
		for j > 0 && v > c[points[j-1]] {
			points[j] = points[j-1]
			j--
		}
		points[j] = k
		if len(points) > 8 {
			points = points[:8]
		}
	}
	floor := ^uint64(0)
	for _, p := range ps {
		var best uint64
		for _, k := range points {
			best = max(best, exactRow(x, c, p, k))
		}
		floor = min(floor, best)
	}
	w.WitnessRows += int64(len(points)) * int64(len(ps))
	return floor
}

type bands [65][]int

func (b *bands) put(value uint64, k int) { h := bits.Len64(value); b[h] = append(b[h], k) }
func pivot(gaps, jumps *bands) int {
	// A candidate off the diagonal needs gap <= 4s * positive difference.
	// At threshold 2^h, visit small gaps and large jumps, never both.
	small, big := 0, 0
	for j := 1; j < len(jumps); j++ {
		big += len(jumps[j])
	}
	best, cut := int(^uint(0)>>1), 0
	for j := 0; j < len(gaps); j++ {
		small += len(gaps[j])
		if j > 0 {
			big -= len(jumps[j])
		}
		if small+big < best {
			best = small + big
			cut = j
		}
	}
	return cut
}

type shape struct{ offset, step int }

func makeIndex(x []int, c []uint64, ps []pair, floor uint64, w *TwoStepWork) (map[move][]int, bool) {
	groups := make(map[shape][]move)
	var shapes []shape
	keep := make(map[move][]int)
	for _, p := range ps {
		for _, a := range p {
			if _, ok := keep[a]; !ok {
				keep[a] = nil
				key := shape{a.i - a.j, a.s}
				if _, seen := groups[key]; !seen {
					shapes = append(shapes, key)
				}
				groups[key] = append(groups[key], a)
			}
		}
	}
	w.Moves += int64(len(keep))
	w.Groups += int64(len(groups))
	// Prefer the simple full scan for isolated, unrelated moves.
	if len(groups) > len(ps)/2 || len(ps) < 32 || int64(len(groups))*int64(len(x)) > transferBudget {
		return nil, false
	}
	var gaps bands
	bucket := make([]int, len(c))
	for k, v := range c {
		var g uint64
		if v < floor {
			g = floor - v
		}
		gaps.put(g, k)
		bucket[k] = bits.Len64(g)
	}
	const maxList = 8_000_000
	total := 0
	for _, t := range shapes {
		moves := groups[t]
		var jumps bands
		for r, value := range x {
			diff := value - at(x, r+t.offset)
			if diff > 0 {
				jumps.put(uint64(4)*uint64(t.step)*uint64(diff), r)
			}
		}
		cut := pivot(&gaps, &jumps)
		for _, a := range moves {
			var rows []int
			include := func(k int) {
				d := twice(x, a, k)
				w.Probes++
				if c[k] >= floor || (d > 0 && uint64(d*2) >= floor-c[k]) {
					rows = append(rows, k)
				}
			}
			for j := 0; j <= cut; j++ {
				for _, k := range gaps[j] {
					include(k)
				}
			}
			for j := cut + 1; j < len(jumps); j++ {
				for _, r := range jumps[j] {
					k := a.i + r
					if bucket[k] > cut {
						include(k)
					} else {
						w.Probes++
					}
				}
			}
			total += len(rows)
			if total > maxList || w.Probes > transferBudget {
				return nil, false
			}
			keep[a] = rows
		}
	}
	w.Indexed += int64(total)
	return keep, true
}

// Outside the 4x4 correction positions, a winning or tied maximum
// must be in at least one list: if both linear terms were < gap/2,
// their sum would be < gap. Include equality on both sides.
func indexed(x []int, c []uint64, ps []pair, w *TwoStepWork) []result {
	floor := lowerBound(x, c, ps, w)
	lists, ok := makeIndex(x, c, ps, floor, w)
	if !ok {
		w.Fallback = true
		return reusePrefix(x, c, ps, w)
	}
	mark := make([]int, len(c))
	extra := make([]uint64, len(c))
	all := make([]result, len(ps))
	for index, p := range ps {
		token := index + 1
		cut := shifts(p)
		var points [16]int
		i := 0
		for _, u := range cut {
			for _, v := range cut {
				k := u.index + v.index
				points[i] = k
				i++
				extra[k] += uint64(int64(u.delta) * int64(v.delta))
			}
		}
		var r result
		score := func(k int) {
			if mark[k] == token {
				return
			}
			mark[k] = token
			w.Evaluated++
			r.put(k, c[k]+uint64(twice(x, p[0], k)+twice(x, p[1], k))+extra[k])
		}
		for _, k := range points {
			score(k)
		}
		for _, a := range p {
			for _, k := range lists[a] {
				score(k)
			}
		}
		for _, k := range points {
			extra[k] = 0
		}
		all[index] = r
	}
	return all
}

// Stronger reference: for paths with the same first move, reuse its full
// updated vector and square. Score the second move by a fresh dense pass.
func reusePrefix(x []int, c []uint64, paths []pair, w *TwoStepWork) []result {
	y := make([]int, len(x))
	p0 := make([]uint64, len(c))
	buf := make([]uint64, len(c))
	var last move
	results := make([]result, len(paths))
	for h, p := range paths {
		if p[0] != last || h == 0 {
			last = p[0]
			copy(p0, c)
			update(p0, x, last)
			copy(y, x)
			y[last.i] += last.s
			y[last.j] -= last.s
		}
		copy(buf, p0)
		update(buf, y, p[1])
		var r result
		for k, z := range buf {
			r.put(k, z)
		}
		results[h] = r
	}
	w.Evaluated += int64(len(paths)) * int64(len(c))
	return results
}
