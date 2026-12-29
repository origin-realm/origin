package resident

import (
	"encoding/json"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/proto/spec"
)

func ownChoice(choice Choice) Choice {
	owned := choice
	owned.Targets = append([]string(nil), choice.Targets...)
	owned.Payload = append(json.RawMessage(nil), choice.Payload...)
	return owned
}

func ownContent(content *ContentInstruction) *ContentInstruction {
	if content == nil {
		return nil
	}
	owned := *content
	owned.Targets = append([]string(nil), content.Targets...)
	return &owned
}

func ownRequest(request Request) Request {
	owned := request
	owned.CausalParents = append([]spec.EventID(nil), request.CausalParents...)
	if request.Choices != nil {
		owned.Choices = make([]Choice, len(request.Choices))
		for index, choice := range request.Choices {
			owned.Choices[index] = ownChoice(choice)
		}
	}
	owned.Content = ownContent(request.Content)
	return owned
}

// ownPercept preserves the v1/v2 attempt encoding used by checkpoints and
// provider input hashes. It is not a copy of a receipt-bearing delivery.
func ownPercept(percept spec.Percept) spec.Percept {
	owned := percept
	owned.SourceEvents = append([]spec.EventID(nil), percept.SourceEvents...)
	owned.Observation = append(json.RawMessage(nil), percept.Observation...)
	return owned
}

func ownEnvelope(envelope *spec.SubmissionEnvelope) *spec.SubmissionEnvelope {
	if envelope == nil {
		return nil
	}
	owned := *envelope
	owned.Prayer = append(json.RawMessage(nil), envelope.Prayer...)
	return &owned
}

func ownAnswer(answer *kernel.SubmissionAnswer) *kernel.SubmissionAnswer {
	if answer == nil {
		return nil
	}
	owned := *answer
	return &owned
}

func ownRecord(record Record) Record {
	owned := record
	owned.Request = ownRequest(record.Request)
	owned.Percept = ownPercept(record.Percept)
	owned.Proposal = ownEnvelope(record.Proposal)
	owned.Receipt = ownAnswer(record.Receipt)
	owned.Reasons = append([]string(nil), record.Reasons...)
	return owned
}

func ownResult(status Status, record Record) Result {
	return Result{Status: status, Record: ownRecord(record)}
}

func ownPetition(petition oracle.Petition) oracle.Petition {
	owned := petition
	owned.Dialogue = append([]oracle.Utterance(nil), petition.Dialogue...)
	if petition.Metadata != nil {
		owned.Metadata = make(map[string]string, len(petition.Metadata))
		for key, value := range petition.Metadata {
			owned.Metadata[key] = value
		}
	}
	return owned
}
