package sensory

import "github.com/origin-realm/origin/genesis"

// HostRegistry is the Host's independent offering for one sealed
// configuration. Only the receptor projection the configuration declares is
// offered, so an aion asking for a different one is refused at admission.
func HostRegistry(config Config) (genesis.HostRegistry, error) {
	bindings := []genesis.HostBinding{
		{Kind: genesis.HostLaw, Implementation: DriverImplementation, Version: "0.1.0", Reads: driverReads, Writes: driverWrites},
		{Kind: genesis.HostLaw, Implementation: RunImplementation, Version: "0.1.0", Reads: runReads, Writes: runWrites},
		{Kind: genesis.HostLaw, Implementation: TumbleImplementation, Version: "0.1.0", Reads: tumbleReads, Writes: tumbleWrites},
		{Kind: genesis.HostLaw, Implementation: FeedImplementation, Version: "0.1.0", Reads: feedReads, Writes: feedWrites},
		{Kind: genesis.HostLaw, Implementation: HoldImplementation, Version: "0.1.0", Reads: holdReads, Writes: holdWrites},
		{Kind: genesis.HostTransform, Implementation: config.SensorTransform(), Version: "1.0.0", Reads: []string{SensorPath}},
		{Kind: genesis.HostTransform, Implementation: VigorBandTransform, Version: "1.0.0", Reads: []string{EnergyPath}},
	}
	for index := range bindings {
		if config.Body == BodyDimensioned && bindings[index].Kind == genesis.HostLaw {
			bindings[index].Implementation = dimensionedImplementation(bindings[index].Implementation)
			bindings[index].Reads = dimensionedReads()
			bindings[index].Writes = dimensionedWrites(bindings[index].Writes)
		}
		if config.Body == BodyProducer && bindings[index].Kind == genesis.HostLaw {
			action := bindings[index].Implementation
			bindings[index].Implementation = producerImplementation(action)
			bindings[index].Reads = producerReads()
			bindings[index].Writes = producerWrites(action, bindings[index].Writes)
		}
		digest, err := genesis.SealHostBinding(bindings[index])
		if err != nil {
			return genesis.HostRegistry{}, err
		}
		bindings[index].Digest = digest
	}
	return genesis.NewHostRegistry(bindings...)
}
