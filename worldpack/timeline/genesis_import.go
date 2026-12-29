package timeline

// GenesisImport is an opt-in of one compiled law. The host supplies a fully
// verified history of the same law and uses the resulting native change only
// at step zero. A portable copy still needs its normal parent cut.
type GenesisImport struct {
	EncodeVerifiedSource func(History) ([]byte, error)
	// ReadVerifiedFork decodes the actual native event, without opening
	// files or certifying it. Nil means an ordinary fork; a malformed
	// private record must return an error, not pretend to be ordinary.
	ReadVerifiedFork func(Event) (*VerifiedFork, error)
}

// VerifiedFork separates the source summary from permission to carry the
// raw change. A recognized private change is never an ordinary control.
type VerifiedFork struct {
	SourceDigest string
	Portable     bool
}

func (law ScopedLaw) WithGenesisImport(capability GenesisImport) ScopedLaw {
	law.genesisImport = capability
	return law
}

func (law ScopedLaw) GenesisImport() (GenesisImport, bool) {
	capability := law.genesisImport
	if law.ordinary == nil || law.newWriter == nil || law.newReplay == nil ||
		capability.EncodeVerifiedSource == nil || capability.ReadVerifiedFork == nil {
		return GenesisImport{}, false
	}
	return capability, true
}
