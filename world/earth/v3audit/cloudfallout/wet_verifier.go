package cloudfalloutaudit

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	base "github.com/origin-realm/origin/world/earth/v3audit"
)

type WetVerifier func(wetstep.State, []wetstep.Posting, []wetstep.PhaseWindow, wetstep.Result) error
type WetChecks struct {
	Opening func(wetstep.State, []wetstep.Posting, wetstep.SourceQuote) error
	Final   WetVerifier
}

// NewWetVerifier uses the existing independent four-pool/face/typed-post audit,
// not the wet solver's declarations or its own conservation report. Bind once
// to the immutable complete route list; no missing/nil verifier is successful.
func NewWetVerifier(topology *wetstep.Topology, routeSourceSHA string, routes []wetstep.RouteBinding) (WetVerifier, error) {
	c, err := NewWetChecks(topology, routeSourceSHA, routes)
	return c.Final, err
}
func NewWetChecks(topology *wetstep.Topology, routeSourceSHA string, routes []wetstep.RouteBinding) (WetChecks, error) {
	a, err := base.NewWet(topology, routeSourceSHA, routes)
	if err != nil {
		return WetChecks{}, err
	}
	return WetChecks{Opening: a.CheckQuote, Final: func(before wetstep.State, posts []wetstep.Posting, phases []wetstep.PhaseWindow, result wetstep.Result) error {
		_, err := a.CheckWet(before, posts, phases, result, 86400)
		return err
	}}, nil
}
func RequireWetVerification(verify WetVerifier, before wetstep.State, posts []wetstep.Posting, phases []wetstep.PhaseWindow, result wetstep.Result) error {
	if verify == nil {
		return fmt.Errorf("C fallout audit blocker: independent full final wet verifier missing")
	}
	return verify(before, posts, phases, result)
}
