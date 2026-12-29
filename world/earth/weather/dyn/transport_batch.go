package dyn

import (
	"encoding/binary"
	"fmt"
	"hash/maphash"
	"math"
	"slices"
)

// TransportResumeResult gives either an independent live Session or the error
// that prevented replay of this case's committed prefix.
type TransportResumeResult struct {
	Session *TransportSession
	Err     error
}

// TransportBatchResult holds results in input order. ReplayAttempts counts
// physical calls to TransportSession.Step, including rejected steps. Opening
// a session and forking a closed step boundary do not count as attempts.
type TransportBatchResult struct {
	Cases          []TransportResumeResult
	ReplayAttempts uint64
}

// ResumeTransportBatch rebuilds independent sessions from original openings and
// each case's own committed prefix in TransportRequest.Steps. Cases with an
// identical opening and exact ordered prefix settle that prefix once. A longer
// prefix does not advance a shorter case. A failure blocks only cases that
// require the failed opening or step. Returned sessions share no mutable state.
//
// Supply only confirmed commits made with the ordinary Step schedule and use
// the same transport implementation that originally ran them. For subdivided
// histories, replay each segment with StepWithPaymentSubdivisions and its
// original subdivision. The caller retains the inputs and manages durable
// cursors. This function does not load inventory reports, write cursors,
// apply pending steps or return rounding evidence for replayed steps. It does
// not retain input slices or modify them; do not mutate them during this call.
func ResumeTransportBatch(cases []TransportRequest) TransportBatchResult {
	result := TransportBatchResult{Cases: make([]TransportResumeResult, len(cases))}
	index := transportReplayIndex{
		seed:     maphash.MakeSeed(),
		openings: make(map[uint64][]*transportReplayRoot),
		steps:    make(map[uint64][]*TransportStep),
	}
	for i, request := range cases {
		root := index.opening(request)
		node := &root.node
		for position := range request.Steps {
			node = node.child(index.step(&request.Steps[position]))
		}
		node.cases = append(node.cases, i)
	}
	for _, roots := range index.openings {
		for _, root := range roots {
			root.resume(&result)
		}
	}
	return result
}

type transportReplayRoot struct {
	opening TransportRequest
	node    transportReplayNode
}

type transportReplayNode struct {
	step  *TransportStep
	cases []int
	next  *transportReplayNode
	forks map[*TransportStep]*transportReplayNode
}

func (node *transportReplayNode) child(step *TransportStep) *transportReplayNode {
	if node.next == nil {
		node.next = &transportReplayNode{step: step}
	}
	if node.next.step == step {
		return node.next
	}
	if child := node.forks[step]; child != nil {
		return child
	}
	if node.forks == nil {
		node.forks = make(map[*TransportStep]*transportReplayNode)
	}
	child := &transportReplayNode{step: step}
	node.forks[step] = child
	return child
}

func (root *transportReplayRoot) resume(result *TransportBatchResult) {
	session, err := NewTransportSession(root.opening)
	if err != nil {
		root.node.fail(result.Cases, fmt.Errorf("transport replay opening: %w", err))
		return
	}

	type work struct {
		node    *transportReplayNode
		session *TransportSession
		depth   int
		fork    bool
	}
	pending := []work{{node: &root.node, session: session}}
	for len(pending) != 0 {
		last := len(pending) - 1
		item := pending[last]
		pending[last] = work{}
		pending = pending[:last]
		node, live := item.node, item.session
		if item.fork {
			live = forkTransportSession(live)
		}
		if node.step != nil {
			result.ReplayAttempts++
			if _, err := live.Step(*node.step); err != nil {
				node.fail(result.Cases, fmt.Errorf("transport replay step %d: %w", item.depth, err))
				continue
			}
		}

		for i, caseIndex := range node.cases {
			session := live
			if node.next != nil || i != len(node.cases)-1 {
				session = forkTransportSession(live)
			}
			result.Cases[caseIndex].Session = session
		}
		if node.next == nil {
			continue
		}

		// The other branches take copies before the first branch (queued
		// first, processed last) gets the original live session.
		pending = append(pending, work{node: node.next, session: live, depth: item.depth + 1})
		for _, branch := range node.forks {
			pending = append(pending, work{
				node: branch, session: live, depth: item.depth + 1, fork: true,
			})
		}
	}
}

func (node *transportReplayNode) fail(results []TransportResumeResult, err error) {
	pending := []*transportReplayNode{node}
	for len(pending) != 0 {
		last := len(pending) - 1
		current := pending[last]
		pending = pending[:last]
		for _, caseIndex := range current.cases {
			results[caseIndex].Err = err
		}
		if current.next != nil {
			pending = append(pending, current.next)
		}
		for _, branch := range current.forks {
			pending = append(pending, branch)
		}
	}
}

func forkTransportSession(source *TransportSession) *TransportSession {
	return &TransportSession{
		ledger: source.ledger.ForkCommitted(),
		nx:     source.nx,
		ny:     source.ny,
		cells:  source.cells,
		wet:    source.wet,
	}
}

// A hash only finds candidates. Full equality decides reuse, and no hash or
// node is retained as a checkpoint. Identical step inputs are interned even at
// different positions, but only a common path can share settlement state.
type transportReplayIndex struct {
	seed     maphash.Seed
	openings map[uint64][]*transportReplayRoot
	steps    map[uint64][]*TransportStep
}

func (index *transportReplayIndex) opening(request TransportRequest) *transportReplayRoot {
	request.Steps = nil
	key := index.openingHash(request)
	for _, root := range index.openings[key] {
		other := root.opening
		if request.NX == other.NX && request.NY == other.NY &&
			sameReplayFloats(request.RowAreaM2, other.RowAreaM2) &&
			sameReplayFloats(request.LayerPa, other.LayerPa) &&
			sameReplayFloats(request.ActualLayerPa, other.ActualLayerPa) &&
			(request.VaporKG == nil) == (other.VaporKG == nil) &&
			slices.Equal(request.VaporKG, other.VaporKG) {
			return root
		}
	}
	root := &transportReplayRoot{opening: request}
	index.openings[key] = append(index.openings[key], root)
	return root
}

func (index *transportReplayIndex) step(step *TransportStep) *TransportStep {
	hash := replayHash{}
	hash.SetSeed(index.seed)
	hash.word(uint64(step.Seconds))
	hash.floats(step.X)
	hash.floats(step.Y)
	hash.floats(step.W)
	key := hash.Sum64()
	for _, other := range index.steps[key] {
		if step.Seconds == other.Seconds &&
			sameReplayFloats(step.X, other.X) &&
			sameReplayFloats(step.Y, other.Y) &&
			sameReplayFloats(step.W, other.W) {
			return other
		}
	}
	index.steps[key] = append(index.steps[key], step)
	return step
}

func (index *transportReplayIndex) openingHash(request TransportRequest) uint64 {
	hash := replayHash{}
	hash.SetSeed(index.seed)
	hash.word(uint64(request.NX))
	hash.word(uint64(request.NY))
	hash.floats(request.RowAreaM2)
	hash.floats(request.LayerPa)
	hash.floats(request.ActualLayerPa)
	hash.sliceLength(len(request.VaporKG), request.VaporKG == nil)
	for _, stock := range request.VaporKG {
		hash.word(uint64(stock))
	}
	return hash.Sum64()
}

type replayHash struct {
	maphash.Hash
}

func (hash *replayHash) word(value uint64) {
	var data [8]byte
	binary.LittleEndian.PutUint64(data[:], value)
	_, _ = hash.Write(data[:])
}

func (hash *replayHash) sliceLength(length int, isNil bool) {
	if isNil {
		hash.word(math.MaxUint64)
		return
	}
	hash.word(uint64(length))
}

func (hash *replayHash) floats(values []float64) {
	hash.sliceLength(len(values), values == nil)
	for _, value := range values {
		hash.word(math.Float64bits(value))
	}
}

func sameReplayFloats(left, right []float64) bool {
	return (left == nil) == (right == nil) && slices.EqualFunc(left, right, func(a, b float64) bool {
		return math.Float64bits(a) == math.Float64bits(b)
	})
}
