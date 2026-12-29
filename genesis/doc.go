// Package genesis holds what a world is made of: the Realm loader, the law
// executor, and the owned state they read and write.
//
// The active authoritative entry is the Realm covenant declared in
// proto/spec. An author writes one spec.Realm document and hands its bytes
// to SummonRealm, or its path to SummonRealmFile, together with the
// HostRegistry that NewHostRegistry built from the host's bindings. What
// returns is a *SummonedRealm: the admitted declarations with the indices
// that prove they reach each other. That host registration is structural;
// NewExecutor is what binds each selected law to one callable
// implementation before the law may execute.
//
// Nothing in this package holds Realm authority. On the Realm path it is
// composed in package kernel: kernel.NewRuntime mounts a summoned realm and
// a set of kernel.RuntimeBindings beneath one kernel.Runtime, which holds
// every canonical mutation. kernel.NewRuntimeOnStone and
// kernel.ResumeRuntime raise that same authority over a journal that
// outlives a single process. For a host that supplies its own value readers,
// see Summon in hosts/hosted-values and the call to SummonRealmWithValues.
//
// The legacy manifest and Sovereign line is retained beside the Realm path
// and is not it. LoadWorldPackage reads a directory of JSON declarations
// into a WorldPackage, and EnthroneFromPackage raises the Sovereign that
// rules it, with the tier Envelope, the scheduler and the Vision that serve
// it. This path is retained for legacy compatibility and its tests only.
// New consumers must use the Realm path.
package genesis
