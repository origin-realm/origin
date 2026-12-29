package bridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	VersionCreate        = "origin.run.create/1"
	VersionAcquireWriter = "origin.run.acquire-writer/1"
	VersionState         = "origin.run.state/1"
	VersionAdmit         = "origin.run.admit/1"
	VersionFreeze        = "origin.run.freeze/1"
	VersionDrive         = "origin.run.drive/1"
	VersionSettle        = "origin.run.settle/1"
	VersionRecover       = "origin.run.recover/1"
)

// MarshalRequest encodes one of the eight concrete request types in canonical
// JSON. Go credentials travel in the authenticated adapter context.
func MarshalRequest(request any) ([]byte, error) {
	var version string
	var run RunRef
	var err error
	switch value := request.(type) {
	case OpenRunRequest:
		version = VersionCreate
		err = errors.Join(validateTokens(value.WorldID, value.Key),
			validateDigests(value.Workspace, value.Pack, value.CorpusRoot, value.Policy, value.Generation))
	case AcquireWriterRequest:
		version, run = VersionAcquireWriter, value.Run
		err = validateCounter(value.ExpectedEpoch)
	case StateRequest:
		version, run = VersionState, value.Run
	case Admission:
		version, run = VersionAdmit, value.Run
		request, err = NormalizeAdmission(value)
	case FreezeRequest:
		version, run = VersionFreeze, value.Run
		err = validateFreeze(value.FreezeExpect)
	case DriveRequest:
		version, run = VersionDrive, value.Run
		err = value.FrozenID.Validate()
	case SettleRequest:
		version, run = VersionSettle, value.Run
		err = value.FrozenID.Validate()
	case RecoveryRequest:
		version, run = VersionRecover, value.Run
		err = value.ExpectedRoot.Validate()
		if value.Mode != RecoverInspect && value.Mode != RecoverAdoptVerified {
			err = fmt.Errorf("%w: invalid recovery mode", ErrInvalidWire)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported request type %T", ErrInvalidWire, request)
	}
	if err != nil {
		return nil, err
	}
	return marshalFlat(version, request, run, version != VersionCreate)
}

// UnmarshalRequest verifies the version, exact field names, presence, types and
// domain shapes, and returns the concrete Go request value.
func UnmarshalRequest(raw []byte) (any, error) {
	wire, err := parseWire(raw)
	if err != nil {
		return nil, err
	}
	switch wire.version {
	case VersionCreate:
		return decodeWire[OpenRunRequest](wire, false, MarshalRequest)
	case VersionAcquireWriter:
		return decodeWire[AcquireWriterRequest](wire, true, MarshalRequest)
	case VersionState:
		return decodeWire[StateRequest](wire, true, MarshalRequest)
	case VersionAdmit:
		value, err := decodeWire[Admission](wire, true, MarshalRequest)
		if err != nil {
			return nil, err
		}
		admission, err := NormalizeAdmission(value.(Admission))
		if err != nil {
			return nil, err
		}
		return admission, nil
	case VersionFreeze:
		return decodeWire[FreezeRequest](wire, true, MarshalRequest)
	case VersionDrive:
		return decodeWire[DriveRequest](wire, true, MarshalRequest)
	case VersionSettle:
		return decodeWire[SettleRequest](wire, true, MarshalRequest)
	case VersionRecover:
		return decodeWire[RecoveryRequest](wire, true, MarshalRequest)
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnknownVersion, wire.version)
	}
}

// NormalizeAdmission validates both direct Go calls and decoded requests and
// returns a private copy of the arguments in canonical bridge bytes. In
// particular, whole numbers use native-compatible integer literals.
func NormalizeAdmission(value Admission) (Admission, error) {
	if err := errors.Join(validateRun(value.Run), validateCounter(value.Target), validateTokens(value.Key, value.Verb)); err != nil {
		return Admission{}, err
	}
	if err := validateAdmissionArgs(value.Args); err != nil {
		return Admission{}, err
	}
	canonical, err := canonicalJSON(value.Args, appendAdmissionInteger)
	if err != nil {
		return Admission{}, err
	}
	value.Args = canonical
	return value, nil
}

type wireObject struct {
	version   string
	canonical []byte
	fields    map[string]json.RawMessage
}

func parseWire(raw []byte) (wireObject, error) {
	var fields map[string]json.RawMessage
	shapeErr := json.Unmarshal(raw, &fields)
	var version string
	versionErr := json.Unmarshal(fields["v"], &version)
	encodeNumber := appendBinary64
	if version == VersionAdmit && versionErr == nil {
		// Use original decimal tokens both to validate typed numbers and
		// to render their integer literals. A float round trip can round
		// fractions or lose the magnitude of long balanced exponents.
		encodeNumber = appendAdmissionInteger
	}
	canonical, err := canonicalJSON(raw, encodeNumber)
	if err != nil {
		return wireObject{}, err
	}
	if shapeErr != nil || fields == nil {
		return wireObject{}, fmt.Errorf("%w: expected an object", ErrInvalidWire)
	}
	if versionErr != nil || version == "" {
		return wireObject{}, fmt.Errorf("%w: missing or invalid v", ErrInvalidWire)
	}
	delete(fields, "v")
	return wireObject{version: version, canonical: canonical, fields: fields}, nil
}

func decodeWire[T any](wire wireObject, flatten bool, encode func(any) ([]byte, error)) (any, error) {
	var result T
	if flatten {
		if _, present := wire.fields["run"]; present {
			return nil, fmt.Errorf("%w: expected flat run reference", ErrInvalidWire)
		}
		binding, err := json.Marshal(map[string]json.RawMessage{
			"world_id": wire.fields["world_id"], "run_id": wire.fields["run_id"],
		})
		if err != nil {
			return nil, fmt.Errorf("%w: invalid run reference", ErrInvalidWire)
		}
		wire.fields["run"] = binding
		delete(wire.fields, "world_id")
		delete(wire.fields, "run_id")
	}
	body, err := json.Marshal(wire.fields)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid body", ErrInvalidWire)
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidWire, err)
	}
	expected, err := encode(result)
	if err != nil {
		return nil, err
	}
	// Go's decoder matches field names case-insensitively and accepts a
	// missing or null scalar as its zero value. Compare the re-encoded shape
	// so unknown, misspelled, missing and wrongly nullable fields all fail.
	if !bytes.Equal(wire.canonical, expected) {
		return nil, fmt.Errorf("%w: unexpected, missing or differently typed field", ErrInvalidWire)
	}
	return result, nil
}

func marshalFlat(version string, body any, run RunRef, flatten bool) ([]byte, error) {
	if flatten {
		if err := validateRun(run); err != nil {
			return nil, err
		}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidWire, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	fields["v"] = jsonString(version)
	if flatten {
		delete(fields, "run")
		fields["world_id"] = jsonString(run.WorldID)
		fields["run_id"] = jsonString(run.RunID)
	}
	return marshalCanonical(fields)
}

func jsonString(value string) json.RawMessage {
	return appendJSONString(nil, value)
}
