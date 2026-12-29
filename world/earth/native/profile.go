package native

// PhysicsV2 selects the separate V2 native law. The host seals its complete
// parameter/source document before constructing this value. A nil selector is
// exactly the legacy profile and does not inscribe any new fields.
type PhysicsV2 struct {
	ParametersSHA256 string
}

// PhysicsV3 selects the independent wet-graph law. Its state codec and pinned
// route, shore, geometry and exposure identities do not reinterpret V1/V2.
type PhysicsV3 struct {
	ParametersSHA256 string
}
