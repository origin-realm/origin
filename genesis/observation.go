package genesis

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/origin-realm/origin/proto/spec"
)

const (
	TransformIntegerIdentityV1   = "integer-identity-v1"
	TransformLiteracyV1          = "literacy-v1"
	TransformPassableCategoryV1  = "passable-category-v1"
	TransformTemperatureBandV1   = "temperature-band-v1"
	BasaltPassableMaximumMM      = int64(200)
	BasaltWarmMinimumMK          = int64(300_000)
	BasaltColdMinimumMK          = int64(295_000)
	BasaltCategoryPassable       = "passable"
	BasaltCategoryImpassable     = "impassable"
	BasaltTemperatureWarm        = "warm"
	BasaltTemperatureCold        = "cold"
	BasaltTemperatureDangerously = "dangerously-cold"
)

// ObservationInvocation is the complete owned input to one declared transform.
type ObservationInvocation struct {
	ProfileID  spec.ProfileID
	Channels   []string
	SourcePath string
	Value      any
}

// ObservationTransform converts one authorized canonical fact into one
// canonical field value without receiving state or materialization authority.
type ObservationTransform func(ObservationInvocation) (any, error)

// ObservationDelivery is the only world-to-memory payload: lawful experience
// and, where the world remembers, the receipt that advances its opaque memory
// lineage.
//
// The receipt is a pointer so that a world declaring memory mode "none" is
// structurally receiptless. A zero-valued receipt would be the same lie an
// empty collection tells when it poses as a declaration of absence.
type ObservationDelivery struct {
	Percept       spec.Percept             `json:"percept"`
	MemoryReceipt *spec.MemoryWriteReceipt `json:"memory_write_receipt,omitempty"`
}

// CanonicalBytes renders the exact value AionDecree.Percepts may carry.
func (d ObservationDelivery) CanonicalBytes() ([]byte, error) {
	return spec.CanonicalBytes(d)
}

// Observer owns the executable observation profiles of one summoned realm.
type Observer struct {
	profiles   map[spec.ProfileID]spec.GazeProfile
	residents  map[spec.SelfID]SubjectBinding
	transforms map[string]ObservationTransform

	// remembers carries the declared memory mode into every delivery. A
	// world that remembers nothing must not merely omit receipts by
	// accident; it must be unable to produce one.
	remembers bool
}

// Remembers reports whether the observed world writes perception into a
// memory substrate.
func (o *Observer) Remembers() bool { return o != nil && o.remembers }

// NewObserver binds every declared transform before any resident can observe.
func NewObserver(realm *SummonedRealm, transforms map[string]ObservationTransform) (*Observer, error) {
	if realm == nil {
		return nil, errors.New("observer: no summoned realm")
	}
	declared := realm.Realm()
	if err := declared.Observation.Sanctify(); err != nil {
		return nil, fmt.Errorf("observer: observation covenant: %w", err)
	}
	// The second wall over the memory policy. Sanctify already bound the mode
	// to the receipt; this refuses a policy that reached the runtime by any
	// other road, and it carries the mode into the observer that must honour
	// it rather than reading the word again at every delivery.
	policy := declared.Observation.MemoryPolicy
	if err := policy.Sanctify(); err != nil {
		return nil, fmt.Errorf("observer: %w", err)
	}

	observer := &Observer{
		profiles:   make(map[spec.ProfileID]spec.GazeProfile, len(declared.Observation.Profiles)),
		residents:  make(map[spec.SelfID]SubjectBinding, len(declared.Genesis.Residents)),
		transforms: make(map[string]ObservationTransform),
		remembers:  policy.Remembers(),
	}
	for _, profile := range declared.Observation.Profiles {
		owned, err := ownObservationProfile(profile)
		if err != nil {
			return nil, err
		}
		observer.profiles[profile.ProfileID] = owned
		for _, field := range profile.Fields {
			if len(field.Visibility.Capabilities) != 0 {
				return nil, fmt.Errorf(
					"observer: field %q refuses capability visibility without resolved subject-boundary authority",
					field.Name,
				)
			}
			transform, installed := transforms[field.Transform]
			if !installed || transform == nil {
				return nil, fmt.Errorf("observer: field %q has no callable transform %q", field.Name, field.Transform)
			}
			observer.transforms[field.Transform] = transform
		}
	}
	for _, resident := range declared.Genesis.Residents {
		if _, exists := observer.profiles[resident.ProfileID]; !exists {
			return nil, fmt.Errorf("observer: resident %q has undeclared profile %q", resident.SelfID, resident.ProfileID)
		}
		observer.residents[resident.SelfID] = SubjectBinding{
			SelfID:         resident.SelfID,
			IncarnationID:  resident.IncarnationID,
			MindEpochID:    resident.MindEpochID,
			EntityID:       resident.EntityID,
			ProfileID:      resident.ProfileID,
			ContinuityRoot: spec.ContinuityRoot("root." + string(resident.SelfID)),
		}
	}
	return observer, nil
}

// Render projects one declared resident at one World Moment. The reader has no
// materialization callback: a missing latent fact is an error, never a demand.
func (o *Observer) Render(
	subject SubjectBinding,
	moment spec.WorldMoment,
	causingEventID spec.EventID,
	reader func(path string) (ResolvedFact, error),
	distance func(sourcePath string) (uint64, error),
	priorHead spec.Hash,
) (ObservationDelivery, []ResolvedFact, error) {
	delivery, reads, _, err := o.render(subject, moment, causingEventID, reader, distance, priorHead)
	return delivery, reads, err
}

// RenderCanonical projects the same delivery as Render, returning the bytes
// produced by that render's canonical check.
func (o *Observer) RenderCanonical(
	subject SubjectBinding,
	moment spec.WorldMoment,
	causingEventID spec.EventID,
	reader func(path string) (ResolvedFact, error),
	distance func(sourcePath string) (uint64, error),
	priorHead spec.Hash,
) ([]byte, error) {
	_, _, canonical, err := o.render(subject, moment, causingEventID, reader, distance, priorHead)
	return canonical, err
}

func (o *Observer) render(
	subject SubjectBinding,
	moment spec.WorldMoment,
	causingEventID spec.EventID,
	reader func(path string) (ResolvedFact, error),
	distance func(sourcePath string) (uint64, error),
	priorHead spec.Hash,
) (ObservationDelivery, []ResolvedFact, []byte, error) {
	if o == nil {
		return ObservationDelivery{}, nil, nil, errors.New("observer: no observer")
	}
	if reader == nil {
		return ObservationDelivery{}, nil, nil, errors.New("observer: no authoritative reader")
	}
	if distance == nil {
		return ObservationDelivery{}, nil, nil, errors.New("observer: no declared distance resolver")
	}
	if causingEventID == "" {
		return ObservationDelivery{}, nil, nil, errors.New("observer: delivery refuses an empty causing event")
	}
	if o.remembers {
		if err := validateObservationHash("prior memory head", priorHead); err != nil {
			return ObservationDelivery{}, nil, nil, err
		}
	} else if priorHead != "" {
		return ObservationDelivery{}, nil, nil, errors.New(
			`observer: a world declaring memory mode "none" was handed a prior memory head`)
	}
	standing, declared := o.residents[subject.SelfID]
	if declared && (standing.ContinuityRoot != subject.ContinuityRoot || standing.ProfileID != subject.ProfileID) {
		return ObservationDelivery{}, nil, nil, fmt.Errorf("observer: subject %q contradicts its declared genesis standing", subject.SelfID)
	}
	profile, declared := o.profiles[subject.ProfileID]
	if !declared {
		return ObservationDelivery{}, nil, nil, fmt.Errorf("observer: subject %q has undeclared profile %q", subject.SelfID, subject.ProfileID)
	}

	fields := append([]spec.GazeField(nil), profile.Fields...)
	sort.Slice(fields, func(i, j int) bool {
		if fields[i].Name != fields[j].Name {
			return fields[i].Name < fields[j].Name
		}
		return fields[i].SourcePath < fields[j].SourcePath
	})
	capability := spec.CapabilityID(profile.ProfileID)
	observation := make(map[string]any, len(fields))
	readByRole := make(map[string]ResolvedFact, len(fields))
	readByPath := make(map[string]ResolvedFact, len(fields))
	distanceByRole := make(map[string]uint64, len(fields))
	sourceEvents := make(map[spec.EventID]struct{}, len(fields))

	for _, field := range fields {
		if !observationFieldVisible(field.Visibility, subject.SelfID, capability) {
			continue
		}
		rangeMM, measured := distanceByRole[field.SourcePath]
		if !measured {
			var err error
			rangeMM, err = distance(field.SourcePath)
			if err != nil {
				return ObservationDelivery{}, nil, nil, fmt.Errorf("observer: distance to %q: %w", field.SourcePath, err)
			}
			distanceByRole[field.SourcePath] = rangeMM
		}
		if rangeMM > profile.RangeMM {
			continue
		}

		resolved, read := readByRole[field.SourcePath]
		if !read {
			var err error
			resolved, err = reader(field.SourcePath)
			if err != nil {
				return ObservationDelivery{}, nil, nil, fmt.Errorf("observer: field %q cannot read %q: %w", field.Name, field.SourcePath, err)
			}
			owned, err := ownObservedFact(resolved, moment)
			if err != nil {
				return ObservationDelivery{}, nil, nil, fmt.Errorf("observer: field %q: %w", field.Name, err)
			}
			resolved = owned
			readByRole[field.SourcePath] = resolved
		}

		invocationValue, err := spec.CanonicalValue(resolved.Fact.Value)
		if err != nil {
			return ObservationDelivery{}, nil, nil, fmt.Errorf("observer: field %q source is not canonical: %w", field.Name, err)
		}
		transform := o.transforms[field.Transform]
		projected, err := transform(ObservationInvocation{
			ProfileID:  profile.ProfileID,
			Channels:   append([]string(nil), profile.Channels...),
			SourcePath: field.SourcePath,
			Value:      invocationValue,
		})
		if err != nil {
			return ObservationDelivery{}, nil, nil, fmt.Errorf("observer: transform %q refuses field %q: %w", field.Transform, field.Name, err)
		}
		projected, err = spec.CanonicalValue(projected)
		if err != nil {
			return ObservationDelivery{}, nil, nil, fmt.Errorf("observer: transform %q returned non-canonical field %q: %w", field.Transform, field.Name, err)
		}
		observation[field.Name] = projected
		if prior, present := readByPath[resolved.Path]; present && !sameObservedFact(prior, resolved) {
			return ObservationDelivery{}, nil, nil, fmt.Errorf("observer: concrete source %q resolved to conflicting facts", resolved.Path)
		}
		readByPath[resolved.Path] = resolved
		sourceEvents[resolved.Fact.Writer] = struct{}{}
	}

	observationBytes, err := spec.CanonicalBytes(observation)
	if err != nil {
		return ObservationDelivery{}, nil, nil, fmt.Errorf("observer: observation cannot be canonical: %w", err)
	}
	sources := make([]spec.EventID, 0, len(sourceEvents))
	for event := range sourceEvents {
		sources = append(sources, event)
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i] < sources[j] })
	percept := spec.Percept{
		DeliveryEventID: causingEventID,
		SelfID:          subject.SelfID,
		IncarnationID:   subject.IncarnationID,
		MindEpochID:     subject.MindEpochID,
		WorldTime:       moment,
		SourceEvents:    sources,
		CapabilityID:    capability,
		ObservationHash: spec.DigestOf(observationBytes),
		Observation:     json.RawMessage(append([]byte(nil), observationBytes...)),
	}
	delivery := ObservationDelivery{Percept: percept}
	if o.remembers {
		receipt, err := observationMemoryReceipt(percept, priorHead, causingEventID)
		if err != nil {
			return ObservationDelivery{}, nil, nil, err
		}
		delivery.MemoryReceipt = &receipt
	}
	canonical, err := delivery.CanonicalBytes()
	if err != nil {
		return ObservationDelivery{}, nil, nil, fmt.Errorf("observer: delivery cannot be canonical: %w", err)
	}

	paths := make([]string, 0, len(readByPath))
	for path := range readByPath {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	reads := make([]ResolvedFact, 0, len(paths))
	for _, path := range paths {
		reads = append(reads, readByPath[path])
	}
	return delivery, reads, canonical, nil
}

// BasaltObservationTransforms returns the four exact transforms declared by
// Basalt Cove. Each invocation receives only an owned fact and profile data.
func BasaltObservationTransforms() map[string]ObservationTransform {
	return map[string]ObservationTransform{
		TransformIntegerIdentityV1: func(invocation ObservationInvocation) (any, error) {
			if err := requireObservationChannel(invocation, "touch"); err != nil {
				return nil, err
			}
			value, ok := invocation.Value.(int64)
			if !ok {
				return nil, fmt.Errorf("integer identity requires int64, got %T", invocation.Value)
			}
			return value, nil
		},
		TransformLiteracyV1: func(invocation ObservationInvocation) (any, error) {
			if err := requireObservationChannel(invocation, "literacy"); err != nil {
				return nil, err
			}
			value, ok := invocation.Value.(string)
			if !ok {
				return nil, fmt.Errorf("literacy requires string, got %T", invocation.Value)
			}
			return value, nil
		},
		TransformPassableCategoryV1: func(invocation ObservationInvocation) (any, error) {
			if err := requireObservationChannel(invocation, "sight"); err != nil {
				return nil, err
			}
			water, ok := invocation.Value.(int64)
			if !ok {
				return nil, fmt.Errorf("passable category requires int64, got %T", invocation.Value)
			}
			if water <= BasaltPassableMaximumMM {
				return BasaltCategoryPassable, nil
			}
			return BasaltCategoryImpassable, nil
		},
		TransformTemperatureBandV1: func(invocation ObservationInvocation) (any, error) {
			if err := requireObservationChannel(invocation, "touch"); err != nil {
				return nil, err
			}
			temperature, ok := invocation.Value.(int64)
			if !ok {
				return nil, fmt.Errorf("temperature band requires int64, got %T", invocation.Value)
			}
			switch {
			case temperature >= BasaltWarmMinimumMK:
				return BasaltTemperatureWarm, nil
			case temperature >= BasaltColdMinimumMK:
				return BasaltTemperatureCold, nil
			default:
				return BasaltTemperatureDangerously, nil
			}
		},
	}
}

func ownObservationProfile(profile spec.GazeProfile) (spec.GazeProfile, error) {
	owned := profile
	owned.Channels = append([]string(nil), profile.Channels...)
	owned.Fields = append([]spec.GazeField(nil), profile.Fields...)
	for index := range owned.Fields {
		owned.Fields[index].Visibility.Subjects = append([]spec.SelfID(nil), profile.Fields[index].Visibility.Subjects...)
		owned.Fields[index].Visibility.Capabilities = append([]spec.CapabilityID(nil), profile.Fields[index].Visibility.Capabilities...)
	}
	return owned, nil
}

func ownObservedFact(resolved ResolvedFact, moment spec.WorldMoment) (ResolvedFact, error) {
	if resolved.Path == "" {
		return ResolvedFact{}, errors.New("resolved source refuses an empty concrete path")
	}
	if resolved.Path != "world.time" {
		canonical, err := spec.CanonicalAddress(resolved.Path)
		if err != nil || canonical != resolved.Path {
			return ResolvedFact{}, fmt.Errorf("resolved source refuses non-canonical path %q", resolved.Path)
		}
	}
	if resolved.Fact.Writer == "" {
		return ResolvedFact{}, fmt.Errorf("resolved source %q refuses an empty writer", resolved.Path)
	}
	if resolved.Fact.Moment > moment {
		return ResolvedFact{}, fmt.Errorf("resolved source %q was written in future moment %d", resolved.Path, resolved.Fact.Moment)
	}
	owned, err := spec.CanonicalValue(resolved.Fact.Value)
	if err != nil {
		return ResolvedFact{}, fmt.Errorf("resolved source %q refuses non-canonical value: %w", resolved.Path, err)
	}
	resolved.Fact.Value = owned
	return resolved, nil
}

func sameObservedFact(left, right ResolvedFact) bool {
	return left.Path == right.Path && left.Fact.Writer == right.Fact.Writer &&
		left.Fact.Moment == right.Fact.Moment && reflect.DeepEqual(left.Fact.Value, right.Fact.Value)
}

func observationFieldVisible(visibility spec.VisibilityEdict, subject spec.SelfID, capability spec.CapabilityID) bool {
	if visibility.Audience != "resident" ||
		visibility.Existence != spec.DisclosureDisclosed ||
		visibility.Metadata != spec.DisclosureDisclosed ||
		visibility.PayloadHash != spec.DisclosureDisclosed ||
		visibility.Payload != spec.DisclosureDisclosed {
		return false
	}
	if len(visibility.Subjects) > 0 && !containsObservationName(visibility.Subjects, subject) {
		return false
	}
	return len(visibility.Capabilities) == 0 || containsObservationName(visibility.Capabilities, capability)
}

func containsObservationName[T ~string](values []T, wanted T) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func requireObservationChannel(invocation ObservationInvocation, channel string) error {
	if !containsObservationName(invocation.Channels, channel) {
		return fmt.Errorf("profile %q lacks required %q channel", invocation.ProfileID, channel)
	}
	return nil
}

type observationMemoryHead struct {
	PriorHead spec.Hash    `json:"prior_head"`
	Percept   spec.Percept `json:"percept"`
}

func observationMemoryReceipt(
	percept spec.Percept,
	priorHead spec.Hash,
	committedBy spec.EventID,
) (spec.MemoryWriteReceipt, error) {
	newHead, err := spec.CanonicalDigest(observationMemoryHead{PriorHead: priorHead, Percept: percept})
	if err != nil {
		return spec.MemoryWriteReceipt{}, fmt.Errorf("observer: memory head cannot be sealed: %w", err)
	}
	receipt := spec.MemoryWriteReceipt{
		PerceptEventID: percept.DeliveryEventID,
		PriorHead:      priorHead,
		NewHead:        newHead,
		MindEpochID:    percept.MindEpochID,
		CommittedBy:    committedBy,
	}
	receiptID, err := spec.CanonicalDigest(receipt)
	if err != nil {
		return spec.MemoryWriteReceipt{}, fmt.Errorf("observer: memory receipt cannot be sealed: %w", err)
	}
	receipt.ReceiptID = string(receiptID)
	return receipt, nil
}

func validateObservationHash(kind string, value spec.Hash) error {
	text, ok := strings.CutPrefix(string(value), "sha256:")
	if !ok || len(text) != 64 {
		return fmt.Errorf("observer: %s refuses a malformed SHA-256", kind)
	}
	decoded, err := hex.DecodeString(text)
	if err != nil || len(decoded) != 32 || text != strings.ToLower(text) {
		return fmt.Errorf("observer: %s refuses a malformed SHA-256", kind)
	}
	return nil
}
