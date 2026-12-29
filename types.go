// Package origin defines the universal types shared by all layers.
// Proto schemas align to these types — never the reverse.
package origin

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"
)

// ─── Identity ────────────────────────────────────────────────────────────────

// A Sigil, once minted, is eternal and unrepeatable.
type Sigil string

// MintSigil draws from entropy a name that will never collide.
func MintSigil() Sigil {
	entropy := make([]byte, 16)
	_, _ = rand.Read(entropy)
	return Sigil(hex.EncodeToString(entropy))
}

// ─── Time ────────────────────────────────────────────────────────────────────

// A Moment is the indivisible atom of world-time.
type Moment uint64

// An Epoch names an age in the chronicle of the world.
type Epoch string

// ─── Space ───────────────────────────────────────────────────────────────────

// Position is a point in the firmament.
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z"`
}

// ─── Beings ──────────────────────────────────────────────────────────────────

// A Being is that which exists — manifest, mutable, mortal.
type Being struct {
	Sigil      Sigil        `json:"sigil"`
	Archetype  string       `json:"archetype"`
	Components ComponentSet `json:"components"`
	Manifested Moment       `json:"manifested"`
	// The undissolved carry no hour of their unmaking.
	Dissolved *Moment `json:"dissolved,omitempty"`
}

// ComponentSet holds the facets of a being's nature.
type ComponentSet map[string]Component

// A Component is one facet of state, remembering who last shaped it.
type Component struct {
	Name     string      `json:"name"`
	Value    interface{} `json:"value"`
	Modified Moment      `json:"modified"`
	Cause    Sigil       `json:"cause"`
}

// ─── Wills ───────────────────────────────────────────────────────────────────

// WillMode describes the temporal shape of a desire — but it is a shape the
// world declares for a verb, never a choice the petitioner may make.
// Time is not a property of the one who asks; it is a law of the world.
type WillMode int

const (
	WillInstant   WillMode = iota // resolves in a single breath
	WillSustained                 // endures until its aim is met
	WillPeriodic                  // recurs at the world's own rhythm
	WillReactive                  // waits for a condition of the world
)

// Every mode answers to a name.
func (mode WillMode) String() string {
	switch mode {
	case WillInstant:
		return "instant"
	case WillSustained:
		return "sustained"
	case WillPeriodic:
		return "periodic"
	case WillReactive:
		return "reactive"
	default:
		return "unknown"
	}
}

// A Will is a petition — desire made formal, awaiting judgment.
// It names what a soul wishes to do; the world's laws decide how that wish
// unfolds across moments. Time is not a choice of the petitioner.
type Will struct {
	Sigil       Sigil                  `json:"sigil"`
	Petitioner  Sigil                  `json:"petitioner"`
	Verb        string                 `json:"verb"`
	Targets     []Sigil                `json:"targets"`
	Substance   map[string]interface{} `json:"substance"`
	Moment      Moment                 `json:"moment"`
	SubmittedAt time.Time              `json:"submitted_at"`
}

// ─── Decrees ─────────────────────────────────────────────────────────────────

// A Verdict is the sovereign's answer to a petition.
type Verdict int

const (
	VerdictGranted    Verdict = iota // the will was honored in full
	VerdictPartial                   // honored in part, constrained by law
	VerdictDenied                    // the canon forbids it
	VerdictDeferred                  // valid, but the hour is not yet come
	VerdictConflicted                // two wills cannot both be true
)

func (verdict Verdict) String() string {
	switch verdict {
	case VerdictGranted:
		return "granted"
	case VerdictPartial:
		return "partial"
	case VerdictDenied:
		return "denied"
	case VerdictDeferred:
		return "deferred"
	case VerdictConflicted:
		return "conflicted"
	default:
		return "unknown"
	}
}

// A Decree is history made permanent — irrevocable once sealed.
type Decree struct {
	Seal       Sigil   `json:"seal"`
	Moment     Moment  `json:"moment"`
	WillSigil  Sigil   `json:"will_sigil"`
	Petitioner Sigil   `json:"petitioner"`
	Verb       string  `json:"verb"`
	Verdict    Verdict `json:"verdict"`
	Canon      string  `json:"canon"`
	Subjects   []Sigil `json:"subjects"`
	Deltas     []Delta `json:"deltas"`
	// The witnesses name this lineage "causation"; both words mean the same forebears.
	Ancestry []Sigil `json:"causation"`
	// Enacted is the wall clock of the act, not a world fact. It is
	// operational record only — it takes no part in ordering, identity, or
	// any comparison, nothing reads it, and the legacy line keeps no replay
	// promise for it to break.
	Enacted time.Time `json:"enacted"`
	// Accomplished marks the moment a sustained will reached its natural end —
	// the siege is over, the courage is restored, the foe is fallen.
	// After it, the desire bears no more fruit.
	Accomplished bool `json:"accomplished,omitempty"`
}

// A Delta is a single scar left on the world by a decree.
type Delta struct {
	Subject   Sigil       `json:"subject"`
	Component string      `json:"component"`
	Before    interface{} `json:"before"`
	After     interface{} `json:"after"`
}

// ─── Ordering ────────────────────────────────────────────────────────────────

// WillFingerprint distills a will's desire into a deterministic digest —
// the same wish, voiced in the same hour, always bears the same name.
// The will's own sigil is a birthmark of chance and takes no part in the
// ordering, lest randomness corrupt the fate the world has sworn to be fair.
func WillFingerprint(will *Will, moment Moment) [32]byte {
	hasher := sha256.New()

	hour := make([]byte, 8)
	binary.BigEndian.PutUint64(hour, uint64(moment))
	hasher.Write(hour)
	hasher.Write([]byte(will.Petitioner))
	hasher.Write([]byte{0})
	hasher.Write([]byte(will.Verb))
	hasher.Write([]byte{0})

	// Targets are ordered. Substance objects are not: a Go struct uses
	// declaration order, but the same object raised as a map uses key order.
	targets, _ := json.Marshal(will.Targets)
	hasher.Write(targets)
	hasher.Write([]byte{0})
	substance, _ := json.Marshal(will.Substance)
	var values map[string]any
	decoder := json.NewDecoder(bytes.NewReader(substance))
	decoder.UseNumber()
	if decoder.Decode(&values) == nil {
		orderingNumbers(values)
		substance, _ = json.Marshal(values)
	}
	hasher.Write(substance)

	var digest [32]byte
	copy(digest[:], hasher.Sum(nil))
	return digest
}

// A decimal or exponent in a petition returns as a float from the legacy
// journal. Match its spelling only when the decimal value survives; never
// pass integer counters through a float or conflate distinct long fractions.
func orderingNumbers(value any) any {
	switch v := value.(type) {
	case json.Number:
		if strings.ContainsAny(v.String(), ".eE") {
			f, err := v.Float64()
			if err != nil {
				return v
			}
			text, _ := json.Marshal(f)
			if string(text) != v.String() {
				x, ok := new(big.Rat).SetString(v.String())
				y, valid := new(big.Rat).SetString(string(text))
				if ok && valid && x.Cmp(y) == 0 {
					return f
				}
			}
		}
	case map[string]any:
		for k, x := range v {
			v[k] = orderingNumbers(x)
		}
	case []any:
		for i, x := range v {
			v[i] = orderingNumbers(x)
		}
	}
	return value
}

// DeterministicOrder resolves simultaneity into sequence.
// Given the same wills at the same moment, the order is always the same.
//
// This holds only if the wills given are the wills the ledger remembers —
// the very Sigil each once bore, not a fresh one minted in its likeness.
// A replay that regenerates wills rather than recalling them breaks the
// order it seeks to restore, for a new Sigil is a new birthmark, and the
// tiebreak below reads birthmarks. The v2 journal binds every will to its
// decree by Sigil, so a recall from the ledger satisfies this; a caller who
// reconstructs wills from scratch does not, and must not expect the same order.
func DeterministicOrder(wills []*Will, moment Moment) []*Will {
	type scoredWill struct {
		will *Will
		hash [32]byte
	}

	scored := make([]scoredWill, len(wills))
	for index, will := range wills {
		scored[index].will = will
		scored[index].hash = WillFingerprint(will, moment)
	}

	// Two petitions voiced identically in the same hour are, in content,
	// one and the same wish — the fingerprint alone cannot tell them apart.
	// Left untiebroken, sort.SliceStable would fall back to input order,
	// and input order is the Passage's drain order: whichever oracle answered
	// fastest. That is the very unfairness DeterministicOrder was sworn to end.
	//
	// The Sigil breaks the tie here, though it may never enter the fingerprint.
	// Inside the fingerprint it would corrupt content-equality itself: two
	// replays minting fresh, random Sigils for the same wish would then hash
	// to different fingerprints, and the world's judgment of "the same desire"
	// would depend on the dice of crypto/rand. Here, at the tiebreak, the harm
	// is reversed: the Sigil is consulted only after content has already
	// agreed, and only to give a total order to what content left tied. A
	// replay that recalls the same recorded wills recalls the same Sigils
	// with them, so the tiebreak reproduces the same order every time — see
	// the precondition documented above.
	sort.SliceStable(scored, func(i, j int) bool {
		if cmp := bytes.Compare(scored[i].hash[:], scored[j].hash[:]); cmp != 0 {
			return cmp < 0
		}
		return scored[i].will.Sigil < scored[j].will.Sigil
	})

	ordered := make([]*Will, len(wills))
	for index, entry := range scored {
		ordered[index] = entry.will
	}
	return ordered
}

// ─── Laments ─────────────────────────────────────────────────────────────────

// LamentKind names the shape of sorrow.
type LamentKind int

const (
	LamentNotFound    LamentKind = iota // what was sought has passed from the world
	LamentForbidden                     // the path exists but is barred to you
	LamentConflict                      // two truths cannot occupy one moment
	LamentInvalid                       // the petition arrived malformed, unreadable
	LamentExhausted                     // nothing remains to give
	LamentUnreachable                   // the far shore cannot be reached
	LamentInternal                      // something broke that should not break
)

// A Lament carries grief with enough context to mourn precisely.
type Lament struct {
	Kind    LamentKind
	Message string
	Cause   error
	Context map[string]string
}

func (lament *Lament) Error() string {
	if lament.Cause != nil {
		return fmt.Sprintf("[%d] %s: %v", lament.Kind, lament.Message, lament.Cause)
	}
	return fmt.Sprintf("[%d] %s", lament.Kind, lament.Message)
}

func (lament *Lament) Unwrap() error { return lament.Cause }

// NewLament gives form to sorrow.
func NewLament(kind LamentKind, message string) *Lament {
	return &Lament{Kind: kind, Message: message}
}

// Wrap names the deeper wound beneath this lament.
func (lament *Lament) Wrap(cause error) *Lament {
	lament.Cause = cause
	return lament
}

// With attaches a fragment of context to the grief.
func (lament *Lament) With(key, value string) *Lament {
	if lament.Context == nil {
		lament.Context = make(map[string]string)
	}
	lament.Context[key] = value
	return lament
}
