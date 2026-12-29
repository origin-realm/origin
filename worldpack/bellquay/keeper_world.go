package bellquay

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	keeperAion     = "bellquay.keeper-shift"
	keeperGaze     = "bellquay/keeper-holder-mine-v1"
	miraProfile    = "bell-keeper-mira"
	renProfile     = "bell-keeper-ren"
	clerkProfile   = "visiting-clerk"
	bellQuayAnchor = "bell-quay"
	lowHolder      = "entities.low-bell.holder"
	highHolder     = "entities.high-bell.holder"
	originalSeal   = spec.Hash("sha256:6dec2c3d6ee732049ba5f21ccebabd22a9df07189a0106bb71129588d47047b9")
)

// keeperWorld is a separate installation. Installing the original scripture
// still uses installedHost, which has neither holder transform nor fields.
func keeperWorld() (*kernel.HostedRealm, error) {
	declaration, err := keeperDeclaration(scripture)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(declaration)
	if err != nil {
		return nil, err
	}
	extra := genesis.HostBinding{
		Kind: genesis.HostTransform, Implementation: keeperGaze, Version: LawVersion,
		Reads: []string{lowHolder, highHolder},
	}
	host, _, err := Host(&extra, keeperOwnHolder)
	if err != nil {
		return nil, err
	}
	return host.Summon(raw)
}

func keeperDeclaration(original []byte) (spec.Realm, error) {
	var realm spec.Realm
	if err := json.Unmarshal(original, &realm); err != nil {
		return spec.Realm{}, err
	}
	if err := checkKeeperRoster(realm); err != nil {
		return spec.Realm{}, err
	}
	if realm.Identity.ContentHash != originalSeal {
		return spec.Realm{}, errors.New("keeper shift requires the pinned Bell Quay base")
	}
	if err := spec.VerifyContentHash(realm); err != nil {
		return spec.Realm{}, fmt.Errorf("keeper shift base: %w", err)
	}
	for i := range realm.Observation.Profiles {
		profile := &realm.Observation.Profiles[i]
		self := keeperForProfile(profile.ProfileID)
		if self == "" {
			continue // The unchanged clerk profile may still receive status.
		}
		profile.Fields = append(profile.Fields,
			keeperMineField("low-bell-mine", lowHolder, self),
			keeperMineField("high-bell-mine", highHolder, self),
		)
	}
	realm.Identity.AionID = keeperAion
	realm.Identity.Name = "Bell Quay Keeper Shift"
	computed, err := spec.ComputeContentHash(realm)
	if err != nil {
		return spec.Realm{}, err
	}
	realm.Identity.ContentHash = computed
	return realm, nil
}

func checkKeeperRoster(realm spec.Realm) error {
	// Profile names are not person IDs. Accept only these original
	// body/incarnation/epoch assignments, and only the original guest
	// destination; an extra or aliased subject cannot inherit either profile.
	standing := []spec.DeclaredResident{
		{SelfID: Mira, EntityID: "mira", ProfileID: miraProfile,
			IncarnationID: "incarnation.self.bellquay.mira", MindEpochID: "mind.self.bellquay.mira"},
		{SelfID: Ren, EntityID: "ren", ProfileID: renProfile,
			IncarnationID: "incarnation.self.bellquay.ren", MindEpochID: "mind.self.bellquay.ren"},
	}
	if !slices.Equal(realm.Genesis.Residents, standing) || len(realm.Genesis.InitialEntities) < len(standing) ||
		!slices.Equal(realm.Genesis.EntranceAnchors, []spec.LocationID{bellQuayAnchor}) {
		return errors.New("keeper shift requires the exact two declared keeper standings")
	}
	for i, keeper := range standing {
		body := realm.Genesis.InitialEntities[i]
		position := body.Components["location"]
		var anchor spec.LocationID
		if body.EntityID != keeper.EntityID || body.Archetype != "bell-keeper" || body.Location != bellQuayAnchor ||
			json.Unmarshal(position, &anchor) != nil || anchor != bellQuayAnchor {
			return errors.New("keeper shift requires the original keeper positions and bodies")
		}
	}
	profiles := realm.Observation.Profiles
	if len(profiles) != 3 || profiles[0].ProfileID != miraProfile || profiles[1].ProfileID != renProfile ||
		profiles[2].ProfileID != clerkProfile || realm.Observation.MemoryPolicy != (spec.MemoryEdict{Mode: spec.MemoryModeNone}) {
		return errors.New("keeper shift requires the original three profiles and no memory")
	}
	entry := realm.Boundary.Admission
	if entry.DestinationProfile != clerkProfile || entry.DestinationArchetype != clerkProfile ||
		entry.EntranceAnchor != bellQuayAnchor || !entry.CreateLocalBody || !entry.RequireExclusiveLease {
		return errors.New("keeper shift admission may only create the original visiting clerk")
	}
	return nil
}

func keeperMineField(name, path string, self spec.SelfID) spec.GazeField {
	return spec.GazeField{
		Name: name, SourcePath: path, Transform: keeperGaze,
		Visibility: spec.VisibilityEdict{
			Existence: spec.DisclosureDisclosed, Metadata: spec.DisclosureDisclosed,
			PayloadHash: spec.DisclosureDisclosed, Payload: spec.DisclosureDisclosed,
			Audience: spec.AudienceResident, Subjects: []spec.SelfID{self},
		},
	}
}

func keeperForProfile(profile spec.ProfileID) spec.SelfID {
	switch profile {
	case miraProfile:
		return Mira
	case renProfile:
		return Ren
	default:
		return ""
	}
}

func keeperOwnHolder(invocation genesis.ObservationInvocation) (any, error) {
	self := keeperForProfile(invocation.ProfileID)
	if self == "" || (invocation.SourcePath != lowHolder && invocation.SourcePath != highHolder) {
		return nil, errors.New("keeper holder transform refuses the profile or source")
	}
	holder, ok := invocation.Value.(string)
	if !ok {
		return nil, errors.New("keeper holder transform requires a holder identity")
	}
	// An unassigned slot or any other holder is false. No holder name
	// leaves this transform, and duty status remains a separate field.
	return holder == string(self), nil
}
