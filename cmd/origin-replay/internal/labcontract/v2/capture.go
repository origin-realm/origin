package v2

import (
	"errors"
	"strings"
)

type CaptureClass string

const (
	CaptureOfficialHTTP CaptureClass = "official-http-body"
	CaptureTranscript   CaptureClass = "transcript"
	CaptureUnavailable  CaptureClass = "unavailable"
)

type CapturePolicy struct {
	Class     CaptureClass `json:"class"`
	Authority ArtifactRef  `json:"authority"`
}

func (p CapturePolicy) validate() error {
	switch p.Class {
	case CaptureOfficialHTTP, CaptureTranscript, CaptureUnavailable:
		return p.Authority.Validate()
	default:
		return errors.New("unknown capture class")
	}
}

type RedactedArtifact struct {
	Artifact         ArtifactRef `json:"artifact"`
	TransformVersion string      `json:"transform_version"`
	SourceDigest     Digest      `json:"source_digest,omitempty"`
}

type Capture struct {
	Class     CaptureClass       `json:"class"`
	Authority ArtifactRef        `json:"authority"`
	Request   *ArtifactRef       `json:"request,omitempty"`
	Response  *ArtifactRef       `json:"response,omitempty"`
	Redacted  []RedactedArtifact `json:"redacted,omitempty"`
	Bytes     uint64             `json:"bytes"`
}

func (capture Capture) validate(request Request) error {
	if capture.Class != request.CapturePolicy.Class || capture.Authority != request.CapturePolicy.Authority {
		return errors.New("capture differs from the authorized source class or authority")
	}
	if capture.Class == CaptureUnavailable && (capture.Request != nil || capture.Response != nil || len(capture.Redacted) != 0 || capture.Bytes != 0) {
		return errors.New("unavailable capture cannot name retained capture bytes")
	}
	var total uint64
	retained := make(map[string]ArtifactRef)
	originals := make(map[Digest]struct{})
	count := func(ref ArtifactRef) error {
		if err := ref.Validate(); err != nil {
			return err
		}
		locator := strings.ToLower(ref.Locator)
		if existing, ok := retained[locator]; ok && existing != ref {
			return errors.New("capture assigns different artifacts to one locator")
		}
		retained[locator] = ref
		if total+ref.Bytes < total {
			return errors.New("capture byte count overflows")
		}
		total += ref.Bytes
		return nil
	}
	for _, ref := range []*ArtifactRef{capture.Request, capture.Response} {
		if ref != nil {
			if err := count(*ref); err != nil {
				return err
			}
			originals[ref.Digest] = struct{}{}
		}
	}
	for _, item := range capture.Redacted {
		if !identifier.MatchString(item.TransformVersion) || (item.SourceDigest != "" && !validDigest(item.SourceDigest)) {
			return errors.New("redacted copy needs transform version and a valid optional source digest")
		}
		_, sameLocator := retained[strings.ToLower(item.Artifact.Locator)]
		_, originalBytes := originals[item.Artifact.Digest]
		if sameLocator || originalBytes || item.SourceDigest == item.Artifact.Digest {
			return errors.New("redacted copy must have a separate locator and changed bytes")
		}
		if err := count(item.Artifact); err != nil {
			return err
		}
	}
	if total != capture.Bytes || total > request.Admission.Reservation.Reserved.CaptureBytes {
		return errors.New("retained capture bytes do not match accounting or exceed the reservation")
	}
	return nil
}
