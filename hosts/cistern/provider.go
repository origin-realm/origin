package cistern

import (
	"context"
	"errors"
	"sync"

	"github.com/origin-realm/origin/nous/oracle"
)

// ScriptedOracle is a deterministic fake decision provider for the executable
// fixture. It supplies strings only; the adapter still applies strict choice
// validation and constructs every Prayer itself.
type ScriptedOracle struct {
	seal    sync.Mutex
	answers []string
	calls   int
}

func NewScriptedOracle(answers ...string) *ScriptedOracle {
	return &ScriptedOracle{answers: append([]string(nil), answers...)}
}

func (provider *ScriptedOracle) Name() string                  { return "cistern-scripted" }
func (provider *ScriptedOracle) Awaken(context.Context) error  { return nil }
func (provider *ScriptedOracle) Silence(context.Context) error { return nil }
func (provider *ScriptedOracle) Calls() int {
	provider.seal.Lock()
	defer provider.seal.Unlock()
	return provider.calls
}
func (provider *ScriptedOracle) Commune(_ context.Context, _ *oracle.Petition) (*oracle.Revelation, error) {
	provider.seal.Lock()
	defer provider.seal.Unlock()
	provider.calls++
	if provider.calls > len(provider.answers) {
		return nil, errors.New("cistern: scripted provider has no next answer")
	}
	return &oracle.Revelation{Content: provider.answers[provider.calls-1]}, nil
}

func (provider *ScriptedOracle) CommuneStream(ctx context.Context, petition *oracle.Petition) (<-chan oracle.Fragment, error) {
	stream := make(chan oracle.Fragment, 1)
	revelation, err := provider.Commune(ctx, petition)
	if err != nil {
		stream <- oracle.Fragment{Err: err}
	} else {
		stream <- oracle.Fragment{Content: revelation.Content, Done: true}
	}
	close(stream)
	return stream, nil
}
