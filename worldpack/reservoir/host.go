package reservoir

import "github.com/origin-realm/origin/genesis"

// HostBindingsOffered is this host's independent structural offering.
func HostBindingsOffered() ([]genesis.HostBinding, error) {
	offered := []genesis.HostBinding{
		{
			Kind: genesis.HostLaw, Implementation: AdjustImplementation, Version: "0.1.0",
			Reads:  []string{SubjectCapacityPath, SubjectDrainsPath, SubjectFillsPath, SubjectLevelPath},
			Writes: []string{SubjectDrainsPath, SubjectFillsPath, SubjectLevelPath},
		},
		{
			Kind: genesis.HostLaw, Implementation: WaitImplementation, Version: "0.1.0",
			Reads: []string{SubjectWaitsPath}, Writes: []string{SubjectWaitsPath},
		},
		{
			Kind: genesis.HostTransform, Implementation: IdentityTransform, Version: "1.0.0",
			Reads: []string{CapacityPath, DrainsPath, FillsPath, LevelPath, TargetPath, WaitsPath},
		},
	}
	for index := range offered {
		digest, err := genesis.SealHostBinding(offered[index])
		if err != nil {
			return nil, err
		}
		offered[index].Digest = digest
	}
	return offered, nil
}

// HostRegistry returns the exact host contracts used to summon the world.
func HostRegistry() (genesis.HostRegistry, error) {
	bindings, err := HostBindingsOffered()
	if err != nil {
		return genesis.HostRegistry{}, err
	}
	return genesis.NewHostRegistry(bindings...)
}

// HostRoster renders this host's own offering for sanctify-aion.
func HostRoster() ([]byte, error) {
	registry, err := HostRegistry()
	if err != nil {
		return nil, err
	}
	return genesis.MarshalHostRosterV2(registry)
}
