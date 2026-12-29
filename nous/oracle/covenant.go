// Package oracle provides communion with language models.
//
// Two protocol families bind all known oracles:
//   - The OpenAI tongue (spoken by OpenAI, DeepSeek, Kimi, MiniMax, Zhipu)
//   - The Anthropic rite (spoken only by Claude)
//
// One protocol engine per family. One covenant above them all.
package oracle

import (
	"context"
	"time"
)

// Voice identifies who speaks within a dialogue.
// There are only three speakers in any communion.
type Voice string

const (
	// VoiceSystem is the world itself — context, law, constraint.
	VoiceSystem Voice = "system"

	// VoiceSoul is the petitioner — the one who seeks knowledge.
	VoiceSoul Voice = "soul"

	// VoiceOracle is the answerer — the higher power that reveals.
	VoiceOracle Voice = "oracle"
)

// Utterance is a single spoken truth within a dialogue.
type Utterance struct {
	Voice   Voice
	Content string
}

// Petition is the formal request carried to an oracle.
// It bears the dialogue so far, and the constraints upon the answer.
//
// Temperature must be a finite number; NaN and either infinity cannot be
// inscribed and are refused before any request. A temperature of zero or less
// is left unspoken, so the provider's own default stands.
type Petition struct {
	Dialogue    []Utterance
	Temperature float64
	MaxTokens   int
	Metadata    map[string]string
}

// Revelation is what returns from beyond — the oracle's answer made manifest.
type Revelation struct {
	Content string
}

// Fragment is what an oracle sends over a communion channel.
//
// The shape allows for a revelation spoken in pieces, but no oracle in this
// package speaks that way: each sends exactly one Fragment. Done marks the
// revelation complete; Err marks the communion failed, and is never set
// together with Done.
type Fragment struct {
	Content string
	Done    bool
	Err     error
}

// Oracle is the sacred covenant that all language model providers must fulfill.
// Any entity that can receive a petition and return a revelation is an oracle.
type Oracle interface {
	// Name reveals the oracle's true name.
	Name() string

	// Awaken prepares the oracle for communion. The oracle may refuse
	// if it lacks the sigils (keys) or conditions required to speak.
	Awaken(ctx context.Context) error

	// Commune sends a petition and awaits the complete revelation.
	Commune(ctx context.Context, petition *Petition) (*Revelation, error)

	// CommuneStream sends a petition and returns a channel bearing the
	// outcome of one Commune. The oracles here buffer rather than stream:
	// exactly one Fragment is sent — the whole revelation with Done set, or
	// the failure with Err set — and then the channel is closed. The error
	// returned beside the channel reports only a refusal to begin.
	CommuneStream(ctx context.Context, petition *Petition) (<-chan Fragment, error)

	// Silence releases the oracle from service. After silence,
	// no further communion is possible without re-awakening.
	Silence(ctx context.Context) error
}

// defaultTimeout is the span a silent oracle is suffered before the
// communion is judged lost. A hung god must not hold the world hostage.
const defaultTimeout = 60 * time.Second

// timeoutBearer is any oracle that can be bound to a span of time.
type timeoutBearer interface {
	bindTimeout(time.Duration)
}

// WithTimeout crowns every communion with a time limit.
// A silent oracle is a dead world; no petition may wait forever.
// The span is bound to the oracle's transport, and the option holds
// for every oracle that honours the covenant.
func WithTimeout[T timeoutBearer](d time.Duration) func(T) {
	return func(t T) { t.bindTimeout(d) }
}
