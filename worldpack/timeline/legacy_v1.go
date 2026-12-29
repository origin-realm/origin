package timeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
)

const (
	// LegacyEclipseKind names the original v1 eclipse law, not a modern
	// world that happens to use the same kind.
	LegacyEclipseKind = "orbit-eclipse"
	maxV1Steps        = (math.MaxInt-1)/deedsPerMoment - 1
)

// LegacyV1Rule opens histories written by the original standalone solar
// ledger. It admits only the known v1 models, with no modern step input or
// branch changes. New callers should use Rule.
type LegacyV1Rule struct {
	Kind    string
	Steps   int
	Initial func() ([]byte, error)
	Next    func(step int, prev []byte, cno bool) ([]byte, error)
}

func (r LegacyV1Rule) session() *Session {
	return &Session{
		rule:     Rule{Kind: r.Kind, Steps: r.Steps, Initial: r.Initial, Next: r.Next},
		legacyV1: true,
	}
}

// Run creates or resumes a standalone v1 history.
func (r LegacyV1Rule) Run(dir string, until int) (History, error) {
	return r.session().RunWith(dir, until, Options{})
}

// Verify replays a standalone v1 history without modifying it.
func (r LegacyV1Rule) Verify(dir string) (History, error) {
	return r.session().Verify(dir)
}

// Fork copies a prefix of an original v1 solar history and switches off CNO.
func (r LegacyV1Rule) Fork(src, dst string, at, until int) (History, error) {
	return r.session().fork(src, dst, at, until)
}

func (s *Session) check(dir string, until int) error {
	r := s.rule
	if !s.legacyV1 {
		return r.check(dir, until)
	}
	if dir == "" || !r.isV1Kind() || r.Initial == nil || r.Next == nil ||
		r.Steps < 1 || r.Steps > maxV1Steps || until < 0 || until > r.Steps {
		return errors.New("solar ledger: expected a directory, a supported model rule, and a step in 0..Steps")
	}
	return nil
}

func (r Rule) isV1Kind() bool {
	return r.stellar() || r.Kind == "orbit" || r.Kind == LegacyEclipseKind
}

// V1 realm identities and journal bytes depend on these original bindings.
func legacyV1StepLaw(kind string) (string, string) {
	switch kind {
	case SF3Kind:
		return "solar/advance-sf3-v2", "2.0.0"
	case LegacyEclipseKind:
		return "solar/advance-orbit-eclipse-v1", worldVersion
	default:
		return "solar/advance-model-v1", worldVersion
	}
}

// v1Cut is the standalone ledger's wire view. Unknown fields have always
// been ignored there, including on the nested fork; do not decode modern
// fields as if they were part of this protocol.
type v1Cut struct {
	Version  int    `json:"version"`
	Kind     string `json:"kind"`
	Steps    int    `json:"model_steps"`
	Position int    `json:"position"`
	Bytes    int64  `json:"bytes"`
	Root     string `json:"prefix_root"`
	Pending  bool   `json:"pending,omitempty"`
	Fork     *struct {
		At     int    `json:"step"`
		Parent string `json:"source_prefix_root"`
	} `json:"fork,omitempty"`
}

func readV1Cut(dir string) (cut, []byte, error) {
	var wire v1Cut
	raw, err := os.ReadFile(filepath.Join(dir, cutName))
	if err != nil {
		return cut{}, nil, err
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return cut{}, nil, fmt.Errorf("solar ledger: invalid cut: %w", err)
	}
	c := cut{Version: wire.Version, Kind: wire.Kind, Steps: wire.Steps,
		Position: wire.Position, Bytes: wire.Bytes, Root: wire.Root, Pending: wire.Pending}
	if wire.Fork != nil {
		c.Fork = &forkPoint{At: wire.Fork.At, Parent: wire.Fork.Parent}
	}
	return c, raw, nil
}

// LegacyV1Kind identifies the model in a standalone v1 cut, before ownership
// is taken. A missing cut identifies a new run.
func LegacyV1Kind(dir string) (string, error) {
	c, _, err := readV1Cut(dir)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if c.Version != formatVersion || c.Kind == "" {
		return "", fmt.Errorf("unsupported cut %d / %q in %s", c.Version, c.Kind, dir)
	}
	return c.Kind, nil
}

func (s *Session) loadCutBytes(dir string) (cut, []byte, error) {
	if !s.legacyV1 {
		return loadCutBytes(dir, s.rule)
	}
	c, raw, err := readV1Cut(dir)
	if err != nil {
		return c, nil, err
	}
	if err := validateCut(c, s.rule, false); err != nil {
		return c, nil, err
	}
	return c, raw, nil
}

// The old fork authenticates the source's committed extent and selects the
// inherited prefix. Only the destination replays that prefix: a source may
// have later steps outside the law supplied for the child.
func (s *Session) v1ForkPrefix(src string, at int) (prefix []byte, position int, err error) {
	position = 1 + deedsPerMoment*at
	err = withReader(src, false, func() error {
		c, _, err := s.loadCutBytes(src)
		if err != nil {
			return err
		}
		if c.Fork != nil || c.Position < position {
			return errors.New("solar ledger: fork needs an original timeline that reached the requested step")
		}
		raw, _, _, err := capture(src, c, false)
		if err == nil {
			prefix, err = prefixAt(raw, position)
		}
		return err
	})
	return prefix, position, err
}
