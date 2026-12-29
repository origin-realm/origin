package catchment

import "github.com/origin-realm/origin/genesis"

func HostRegistry() (genesis.HostRegistry, error) {
	return hostRegistry(DriverImplementation, []string{SubjectObstruction, SubjectReading, SubjectReserve, SubjectStore})
}

func ExperimentHostRegistry() (genesis.HostRegistry, error) {
	return hostRegistry(ExperimentDriverImplementation, []string{SubjectForcingMask, SubjectObstruction, SubjectReading, SubjectReserve, SubjectStore})
}

func hostRegistry(forcingImplementation string, forcingReads []string) (genesis.HostRegistry, error) {
	bindings := []genesis.HostBinding{
		{
			Kind: genesis.HostLaw, Implementation: forcingImplementation, Version: "0.1.0",
			Reads: forcingReads, Writes: []string{SubjectReading, SubjectReserve, SubjectStore},
		},
		{
			Kind: genesis.HostLaw, Implementation: InspectImplementation, Version: "0.1.0",
			Reads: []string{SubjectEffort, SubjectObstruction}, Writes: []string{SubjectEffort, SubjectReading},
		},
		{
			Kind: genesis.HostLaw, Implementation: CollectImplementation, Version: "0.1.0",
			Reads:  []string{SubjectEffort, SubjectReserve, SubjectStore},
			Writes: []string{SubjectEffort, SubjectReserve, SubjectStore},
		},
		{
			Kind: genesis.HostLaw, Implementation: ClearImplementation, Version: "0.1.0",
			Reads: []string{SubjectEffort, SubjectObstruction}, Writes: []string{SubjectEffort, SubjectObstruction},
		},
		{
			Kind: genesis.HostLaw, Implementation: RestImplementation, Version: "0.1.0",
			Reads: []string{SubjectEffort}, Writes: []string{SubjectEffort},
		},
		{
			Kind: genesis.HostTransform, Implementation: IdentityTransform, Version: "1.0.0",
			Reads: []string{EffortPath, ReadingPath, ReservePath},
		},
	}
	for i := range bindings {
		digest, err := genesis.SealHostBinding(bindings[i])
		if err != nil {
			return genesis.HostRegistry{}, err
		}
		bindings[i].Digest = digest
	}
	return genesis.NewHostRegistry(bindings...)
}
