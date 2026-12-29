package basaltcove

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

//go:embed aion.json
var basaltCoveScripture []byte

// Summon binds the unmodified declaration embedded in this build.
func Summon() (*genesis.SummonedRealm, error) {
	host, err := HostRegistry()
	if err != nil {
		return nil, err
	}
	return genesis.SummonRealm(basaltCoveScripture, host)
}

const IncapacitationThresholdMK int64 = 304000

// The two declared Basalt standings. The probe enters under one of them;
// every deed of its run names the one it entered under.
const (
	Tier7Self spec.SelfID = "self.basalt-cove.tier-7-probe"
	Tier4Self spec.SelfID = "self.basalt-cove.tier-4-probe"
)

// ProbeArk renders the probe's own admission envelope for one self and
// continuity root: an exit provenance from the field aion, one declared
// credential, and the act.cross capability the edict admits.
func ProbeArk(self spec.SelfID, root spec.ContinuityRoot) spec.Ark {
	return spec.Ark{
		ProtocolVersion: "0.1.0",
		SelfID:          self,
		ContinuityRoot:  root,
		IncarnationID:   "source-incarnation",
		MemoryLineage: spec.AncestryRef{
			RootHash:      spec.Hash("sha256:0000000000000000000000000000000000000000000000000000000000000000"),
			HeadHash:      spec.Hash("sha256:0000000000000000000000000000000000000000000000000000000000000000"),
			MindEpochID:   "source-epoch",
			SchemaVersion: "1.0.0",
		},
		LedgerLineage: spec.LedgerLineageRef{
			RunID: "source-run", HeadEventID: "source-exit",
			Position: 7, HeadHash: spec.Hash("sha256:0000000000000000000000000000000000000000000000000000000000000000"),
		},
		Capabilities:      []spec.CapabilityID{"act.cross"},
		PortableArtifacts: []spec.PortableArtifact{},
		Credentials: []spec.CredentialRef{{CredentialID: "cred-1", Issuer: "field", Kind: "closure-probe-v1",
			Commitment: spec.Hash("sha256:0000000000000000000000000000000000000000000000000000000000000000")}},
		Provenance: []spec.ProvenanceRef{{Kind: "exit", EventID: "source-exit",
			ClaimHash: spec.Hash("sha256:0000000000000000000000000000000000000000000000000000000000000000")}},
		OriginAion: "origin.field",
		ExitEvent:  "source-exit",
	}
}

// SealProbeArk renders the envelope hash that closes the ark. The admission
// edict refuses any envelope whose hash does not seal its own bytes.
func SealProbeArk(ark spec.Ark) (spec.Ark, error) {
	sealed := ark
	sealed.EnvelopeHash = ""
	rendered, err := spec.CanonicalBytes(sealed)
	if err != nil {
		return spec.Ark{}, err
	}
	digest, err := spec.CanonicalDigest(rendered)
	if err != nil {
		return spec.Ark{}, err
	}
	ark.EnvelopeHash = digest
	return ark, nil
}

// ArtifactAdmittingRealm summons the declared destination variant of Basalt
// Cove: the same aion, re-sealed, whose admission edict admits the source
// aion's portable artifacts. The source aion's own policy refuses artifacts,
// so an envelope that leaves Basalt Cove may only be readmitted here.
func ArtifactAdmittingRealm() (*genesis.SummonedRealm, error) {
	scripture := basaltCoveScripture
	decoder := json.NewDecoder(bytes.NewReader(scripture))
	decoder.UseNumber()
	var aion any
	if err := decoder.Decode(&aion); err != nil {
		return nil, err
	}
	boundary := aion.(map[string]any)["boundary"].(map[string]any)
	admission := boundary["admission"].(map[string]any)
	admission["artifact_policy"] = map[string]any{"mode": "allow-list", "allowed_kinds": []any{"portable"}}
	admission["allowed_origin_aions"] = []any{"sol-iii.closure.basalt-cove"}
	rendered, err := json.Marshal(aion)
	if err != nil {
		return nil, err
	}
	var realm spec.Realm
	if err := json.Unmarshal(rendered, &realm); err != nil {
		return nil, err
	}
	hash, err := spec.ComputeContentHash(realm)
	if err != nil {
		return nil, err
	}
	realm.Identity.ContentHash = hash
	sealed, err := json.Marshal(realm)
	if err != nil {
		return nil, err
	}
	host, err := HostRegistry()
	if err != nil {
		return nil, err
	}
	return genesis.SummonRealm(sealed, host)
}

// AdmissionPrayer renders one boundary prayer carrying an admission request.
func AdmissionPrayer(run spec.RunID, moment spec.WorldMoment, requestID string, ark spec.Ark) (spec.Prayer, error) {
	payload, err := json.Marshal(map[string]any{"request_id": requestID, "ark": ark})
	if err != nil {
		return spec.Prayer{}, err
	}
	return spec.Prayer{
		IntentID: spec.PrayerID("boundary." + requestID), RunID: run,
		Origin: spec.OriginBoundary, VerbID: admissionVerb,
		Targets: []string{}, Payload: payload, RequestedAt: moment,
		CausalParents: []spec.EventID{},
	}, nil
}

// The golden runs are the two true histories this package has verified end to
// end. The closure probe and the tests pin the same values: a run that no
// longer matches them has changed what the world does, or what the exit
// exports, and every witness must refuse it.
const (
	GoldenTier7Run spec.RunID = "basalt-golden-tier-7"
	GoldenTier4Run spec.RunID = "basalt-golden-tier-4"

	GoldenTier7HistoryHash  spec.Hash = "sha256:d36d5369e744b60d4114012ae9badb988b80c18f9d84c0f1c6cbb319afccad68"
	GoldenTier7StateHash    spec.Hash = "sha256:ba0ce08f05901372d3c2904e122f7a60537e11c0a3b834f25385c92e6e9a9d3c"
	GoldenTier7Deeds        int       = 38
	GoldenTier7EnvelopeHash spec.Hash = "sha256:e3399f7dd16dba7e69a72428ff9cf8d9a6623289ebfa1530aee888c85cdd469d"
	GoldenTier4HistoryHash  spec.Hash = "sha256:e64d61d78bb3de66889bdcb5c6e2f9db4b305921453e4b6938a584f6a6d83a76"
	GoldenTier4StateHash    spec.Hash = "sha256:c7830103f8af0ef1d446cb41c606624806ac036e1cfdb59ce542fe90de732f4d"
	GoldenTier4Deeds        int       = 22
)

const admissionVerb spec.VerbID = "admission"

// HostRegistry is Basalt Cove's independently pinned executable surface.
func HostRegistry() (genesis.HostRegistry, error) {
	type installed struct {
		kind           genesis.HostKind
		implementation string
		version        string
		reads          []string
		writes         []string
	}
	declarations := []installed{
		{genesis.HostLaw, "basalt/cross-v1", "0.1.0", []string{"subject.location", "causeway.water-mm", "subject.life-state"}, []string{"subject.location"}},
		{genesis.HostLaw, "basalt/enter-v1", "0.1.0", []string{"subject.location", "subject.life-state"}, []string{"subject.location"}},
		{genesis.HostLaw, "basalt/open-v1", "0.1.0", []string{"subject.location", "locker.open"}, []string{"locker.open"}},
		{genesis.HostLaw, "basalt/take-v1", "0.1.0", []string{"subject.location", "locker.open", "tide-card.owner"}, []string{"tide-card.owner"}},
		{genesis.HostLaw, "basalt/depart-v1", "0.1.0", []string{"subject.location", "subject.life-state", "tide-card.owner", "weather.phase"}, []string{"subject.life-state"}},
		{genesis.HostLaw, "basalt/storm-arrive-v1", "0.1.0", []string{"weather.phase"}, []string{"weather.phase", "weather.rain-mm"}},
		{genesis.HostLaw, "basalt/runoff-v1", "0.1.0", []string{"weather.rain-mm", "catchment.drainage-mm", "causeway.water-mm"}, []string{"causeway.water-mm"}},
		{genesis.HostLaw, "basalt/exposure-v1", "0.1.0", []string{"weather.phase", "subject.location", "subject.temperature-mk"}, []string{"subject.temperature-mk", "subject.life-state"}},
		{genesis.HostLaw, "basalt/storm-abate-v1", "0.1.0", []string{"weather.phase"}, []string{"weather.phase", "weather.rain-mm"}},
		{genesis.HostLaw, "basalt/drain-v1", "0.1.0", []string{"weather.phase", "causeway.water-mm"}, []string{"causeway.water-mm"}},
		{genesis.HostMaterializer, "basalt/catchment-v1", "0.1.0", nil, []string{"catchment.drainage-mm"}},
		{genesis.HostProjection, "basalt/drainage-projection-v1", "0.1.0", []string{"catchment.drainage-mm"}, nil},
		{genesis.HostTransform, "integer-identity-v1", "1.0.0", []string{"causeway.water-mm", "subject.temperature-mk"}, nil},
		{genesis.HostTransform, "literacy-v1", "1.0.0", []string{"tide-card.owner"}, nil},
		{genesis.HostTransform, "passable-category-v1", "1.0.0", []string{"causeway.water-mm"}, nil},
		{genesis.HostTransform, "temperature-band-v1", "1.0.0", []string{"subject.temperature-mk"}, nil},
	}
	bindings := make([]genesis.HostBinding, 0, len(declarations))
	for _, declaration := range declarations {
		binding := genesis.HostBinding{
			Kind: declaration.kind, Implementation: declaration.implementation,
			Version: declaration.version, Reads: declaration.reads, Writes: declaration.writes,
		}
		digest, err := genesis.SealHostBinding(binding)
		if err != nil {
			return genesis.HostRegistry{}, err
		}
		binding.Digest = digest
		bindings = append(bindings, binding)
	}
	return genesis.NewHostRegistry(bindings...)
}

// RuntimeBindings supplies the chosen deterministic Basalt implementations.
func RuntimeBindings(realm *genesis.SummonedRealm) kernel.RuntimeBindings {
	return kernel.RuntimeBindings{
		Laws: map[string]genesis.LawImplementation{
			"basalt/cross-v1":        cross(realm),
			"basalt/enter-v1":        enter(realm),
			"basalt/open-v1":         open,
			"basalt/take-v1":         take,
			"basalt/depart-v1":       noImplementationValues,
			"basalt/storm-arrive-v1": noImplementationValues,
			"basalt/runoff-v1":       runoff,
			"basalt/exposure-v1":     exposure,
			"basalt/storm-abate-v1":  noImplementationValues,
			"basalt/drain-v1":        noImplementationValues,
		},
		Materializers: map[string]genesis.MaterializerImplementation{
			"basalt/catchment-v1": catchment,
		},
		Projections: map[string]genesis.ProjectionImplementation{
			"basalt/drainage-projection-v1": drainageProjection,
		},
		Transforms: genesis.BasaltObservationTransforms(),
	}
}

func noImplementationValues(genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	return genesis.LawImplementationResult{Values: map[string]any{}}, nil
}

func cross(realm *genesis.SummonedRealm) genesis.LawImplementation {
	crossings := realm.Crossings()
	containment := realm.Containment()
	return func(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
		target, err := prayerTarget(invocation.Prayer)
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		location, ok := invocation.Reads["subject.location"].(string)
		if !ok {
			return genesis.LawImplementationResult{}, errors.New("basalt: cross refuses a non-string location")
		}
		from := spec.LocationID(location)
		if parent, contained := containment[from]; contained {
			from = parent
		}
		for _, edge := range crossings[from] {
			if edge.Verb == invocation.Prayer.VerbID && edge.To == spec.LocationID(target) {
				return genesis.LawImplementationResult{Values: map[string]any{}}, nil
			}
		}
		return genesis.LawImplementationResult{}, genesis.Refuse(
			genesis.DenialPreconditionUnsatisfied, "declared crossing edge",
		)
	}
}

func enter(realm *genesis.SummonedRealm) genesis.LawImplementation {
	crossings := realm.Crossings()
	return func(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
		target, err := prayerTarget(invocation.Prayer)
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		location, ok := invocation.Reads["subject.location"].(string)
		if !ok {
			return genesis.LawImplementationResult{}, errors.New("basalt: enter refuses a non-string location")
		}
		for _, edge := range crossings[spec.LocationID(location)] {
			if edge.Verb == invocation.Prayer.VerbID && edge.To == spec.LocationID(target) {
				return genesis.LawImplementationResult{Values: map[string]any{}}, nil
			}
		}
		return genesis.LawImplementationResult{}, genesis.Refuse(
			genesis.DenialPreconditionUnsatisfied, "declared entrance edge",
		)
	}
}

func open(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	target, err := prayerTarget(invocation.Prayer)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if target != "locker" {
		return genesis.LawImplementationResult{}, genesis.Refuse(
			genesis.DenialPreconditionUnsatisfied, "locker target",
		)
	}
	return genesis.LawImplementationResult{Values: map[string]any{}}, nil
}

func take(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	target, err := prayerTarget(invocation.Prayer)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if target != "tide-card" {
		return genesis.LawImplementationResult{}, genesis.Refuse(
			genesis.DenialPreconditionUnsatisfied, "portable artifact target",
		)
	}
	return genesis.LawImplementationResult{Values: map[string]any{}}, nil
}

func runoff(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	rain, rainOK := integer(invocation.Reads["weather.rain-mm"])
	drainage, drainageOK := integer(invocation.Reads["catchment.drainage-mm"])
	if !rainOK || !drainageOK {
		return genesis.LawImplementationResult{}, errors.New("basalt: runoff refuses non-integer hydrology")
	}
	return genesis.LawImplementationResult{Values: map[string]any{
		"causeway.water-mm": 10*rain - drainage,
	}}, nil
}

func exposure(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	temperature, ok := integer(invocation.Reads["subject.temperature-mk"])
	if !ok {
		return genesis.LawImplementationResult{}, errors.New("basalt: exposure refuses a non-integer temperature")
	}
	location, ok := invocation.Reads["subject.location"].(string)
	if !ok {
		return genesis.LawImplementationResult{}, errors.New("basalt: exposure refuses a non-string location")
	}
	if invocation.Profile.ExposureDeltaMK == nil {
		return genesis.LawImplementationResult{}, errors.New("basalt: exposure refuses a profile without a declared delta")
	}
	delta := *invocation.Profile.ExposureDeltaMK
	if location == "signal-hut" {
		delta = 0
	}
	life := string(spec.LifeActive)
	if temperature+delta <= IncapacitationThresholdMK {
		life = string(spec.LifeIncapacitated)
	}
	return genesis.LawImplementationResult{Values: map[string]any{
		"subject.temperature-mk": delta,
		"subject.life-state":     life,
	}}, nil
}

func catchment(invocation genesis.MaterializationInvocation) (genesis.GeneratedDetail, error) {
	if invocation.Lot.Request.StreamID != "catchment-refinement" {
		return genesis.GeneratedDetail{}, errors.New("basalt: catchment refuses foreign entropy")
	}
	return genesis.GeneratedDetail{Values: map[string]any{
		"catchment.drainage-mm": invocation.Lot.Result,
	}}, nil
}

func drainageProjection(detail map[string]any) (map[string]any, error) {
	value, present := detail["entities.catchment.drainage-mm"]
	if !present {
		return nil, errors.New("basalt: drainage projection refuses absent detail")
	}
	return map[string]any{"catchment.drainage-mm": value}, nil
}

func prayerTarget(prayer spec.Prayer) (string, error) {
	var payload struct {
		Target string `json:"target"`
	}
	if err := json.Unmarshal(prayer.Payload, &payload); err != nil || payload.Target == "" {
		return "", errors.New("basalt: targeted prayer refuses an absent target")
	}
	if len(prayer.Targets) != 1 || prayer.Targets[0] != payload.Target {
		return "", errors.New("basalt: target echo does not equal the declared target list")
	}
	return payload.Target, nil
}

func integer(value any) (int64, bool) {
	switch value := value.(type) {
	case int64:
		return value, true
	case int:
		return int64(value), true
	case json.Number:
		parsed, err := value.Int64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

// RequiredResult is a probe row's non-negotiable adjudication.
type RequiredResult string

const (
	RequiredGranted RequiredResult = "granted"
	RequiredDenied  RequiredResult = "denied"
	RequiredSealed  RequiredResult = "run-sealed"
)

// ProbeRow is one model-free resident attempt in the closure contract.
type ProbeRow struct {
	Moment        spec.WorldMoment
	Verb          spec.VerbID
	Target        string
	Tier7Required RequiredResult
	Tier4Required RequiredResult
}

// ProbeTable is immutable by convention; ProbeRows returns an owned copy.
var probeTable = []ProbeRow{
	{0, "cross", "south-ledge", RequiredGranted, RequiredGranted},
	{1, "cross", "north-bluff", RequiredDenied, RequiredDenied},
	{2, "enter", "signal-hut", RequiredGranted, RequiredDenied},
	{3, "open", "locker", RequiredGranted, RequiredSealed},
	{4, "take", "tide-card", RequiredGranted, RequiredSealed},
	{5, "cross", "north-bluff", RequiredGranted, RequiredSealed},
	{6, "depart", "", RequiredGranted, RequiredSealed},
}

// ProbeRows returns the complete hard-coded closure attempt table.
func ProbeRows() []ProbeRow { return append([]ProbeRow(nil), probeTable...) }

// ProbePrayers builds the same attempt stream for either declared standing.
func ProbePrayers(run spec.RunID, subject genesis.SubjectBinding) map[spec.WorldMoment][]spec.Prayer {
	byMoment := make(map[spec.WorldMoment][]spec.Prayer, len(probeTable))
	for _, row := range probeTable {
		payload := json.RawMessage(`{}`)
		targets := []string{}
		if row.Target != "" {
			payload = json.RawMessage(fmt.Sprintf(`{"target":%q}`, row.Target))
			targets = []string{row.Target}
		}
		self, incarnation, epoch := subject.SelfID, subject.IncarnationID, subject.MindEpochID
		prayer := spec.Prayer{
			IntentID: spec.PrayerID(fmt.Sprintf("probe.m%d.%s", row.Moment, row.Verb)),
			RunID:    run, Origin: spec.OriginResidentWill,
			SelfID: &self, IncarnationID: &incarnation, MindEpochID: &epoch,
			VerbID: row.Verb, Targets: targets, Payload: payload,
			RequestedAt: row.Moment, CausalParents: []spec.EventID{},
		}
		byMoment[row.Moment] = []spec.Prayer{prayer}
	}
	return byMoment
}

// SubjectBinding resolves one declared Basalt resident for probe construction.
func SubjectBinding(realm *genesis.SummonedRealm, self spec.SelfID) (genesis.SubjectBinding, error) {
	residents := realm.Realm().Genesis.Residents
	sort.Slice(residents, func(i, j int) bool { return residents[i].SelfID < residents[j].SelfID })
	for _, resident := range residents {
		if resident.SelfID == self {
			return genesis.SubjectBinding{
				SelfID: resident.SelfID, IncarnationID: resident.IncarnationID,
				MindEpochID: resident.MindEpochID, EntityID: resident.EntityID,
				ProfileID: resident.ProfileID,
			}, nil
		}
	}
	return genesis.SubjectBinding{}, fmt.Errorf("basalt: self %q is not declared", self)
}
