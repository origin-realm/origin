package resident

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	selectionInstruction = "Choose exactly one offered choice ID. Reply with that ID only; do not add JSON, punctuation, or explanation."
	contentInstruction   = "Produce the requested content as plain UTF-8 text. Return only that content, without surrounding wrappers or unrelated commentary."
	contentFormat        = "utf-8-text"
)

type offeredChoice = struct {
	ID          string `json:"id"`
	Description string `json:"description"`
}

// PolicyDocument is the resident's sealed selection wire shape.
// Named consumer types retain their historical JSON type-error names.
type PolicyDocument = struct {
	Instruction string          `json:"instruction"`
	Percept     spec.Percept    `json:"percept"`
	Choices     []offeredChoice `json:"choices"`
}

type contentEnvelope struct {
	Format   string `json:"format"`
	MaxBytes int    `json:"max_bytes"`
}

type contentProviderDocument struct {
	Instruction string          `json:"instruction"`
	Percept     spec.Percept    `json:"percept"`
	Content     contentEnvelope `json:"content"`
}

type sealedUtterance struct {
	Voice   oracle.Voice `json:"voice"`
	Content string       `json:"content"`
}

type sealedPetition struct {
	Dialogue  []sealedUtterance `json:"dialogue"`
	MaxTokens int               `json:"max_tokens"`
}

type sealedInput struct {
	Domain         string           `json:"domain"`
	Version        uint32           `json:"version"`
	RunID          spec.RunID       `json:"run_id"`
	Scripture      spec.Hash        `json:"scripture"`
	Request        Request          `json:"request"`
	ExpectedMoment spec.WorldMoment `json:"expected_moment"`
	Percept        spec.Percept     `json:"percept"`
	Petition       sealedPetition   `json:"petition"`
}

func validateRequest(request Request) error {
	if !safeRequestID(request.RequestID) {
		return fmt.Errorf("%w: request identity %q is not lawful", ErrInvalidRequest, request.RequestID)
	}
	if request.PrayerID == "" || request.SelfID == "" || request.IncarnationID == "" || request.MindEpochID == "" {
		return fmt.Errorf("%w: prayer or resident standing is empty", ErrInvalidRequest)
	}
	if request.Content != nil {
		if len(request.Choices) != 0 {
			return fmt.Errorf("%w: content request carries %d offered choices", ErrInvalidRequest, len(request.Choices))
		}
		if err := request.Content.Validate(); err != nil {
			return err
		}
	} else {
		if len(request.Choices) == 0 || len(request.Choices) > maxChoices {
			return fmt.Errorf("%w: choice count %d is outside 1..%d", ErrInvalidRequest, len(request.Choices), maxChoices)
		}
		seen := make(map[string]struct{}, len(request.Choices))
		for _, choice := range request.Choices {
			if !safeChoiceID(choice.ID) {
				return fmt.Errorf("%w: choice identity %q is not printable ASCII within %d bytes", ErrInvalidRequest, choice.ID, maxChoiceIDBytes)
			}
			if _, duplicate := seen[choice.ID]; duplicate {
				return fmt.Errorf("%w: duplicate choice identity %q", ErrInvalidRequest, choice.ID)
			}
			seen[choice.ID] = struct{}{}
			if choice.VerbID == "" {
				return fmt.Errorf("%w: choice %q has no verb", ErrInvalidRequest, choice.ID)
			}
			if !utf8.ValidString(choice.Description) {
				return fmt.Errorf("%w: choice %q description is not UTF-8", ErrInvalidRequest, choice.ID)
			}
			if err := spec.RefuseNonScalarJSON(choice.Payload); err != nil {
				return fmt.Errorf("%w: choice %q payload: %v", ErrInvalidRequest, choice.ID, err)
			}
			if _, err := spec.CanonicalBytes(json.RawMessage(choice.Payload)); err != nil {
				return fmt.Errorf("%w: choice %q payload: %v", ErrInvalidRequest, choice.ID, err)
			}
		}
	}
	if !utf8.ValidString(request.Instruction) {
		return fmt.Errorf("%w: instruction is not UTF-8", ErrInvalidRequest)
	}
	return nil
}

// Validate checks the host-authored content shape. It does not accept a
// provider answer; validateContentAnswer checks that separately.
func (content ContentInstruction) Validate() error {
	if content.VerbID == "" {
		return fmt.Errorf("%w: content verb is empty", ErrInvalidRequest)
	}
	if len(content.Targets) != 0 {
		return fmt.Errorf("%w: content targets must be empty", ErrInvalidRequest)
	}
	if content.MaxBytes < 1 || content.MaxBytes > maxContentBytes {
		return fmt.Errorf("%w: content MaxBytes %d is outside 1..%d", ErrInvalidRequest, content.MaxBytes, maxContentBytes)
	}
	return nil
}

// validateContentAnswer is the exact provider gate for content: no trimming,
// non-empty valid UTF-8, no NUL, and no more than the host instruction bound.
func validateContentAnswer(content ContentInstruction, answer string) error {
	if answer == "" {
		return fmt.Errorf("%w: content is empty", ErrInvalidAnswer)
	}
	if !utf8.ValidString(answer) {
		return fmt.Errorf("%w: content is not UTF-8", ErrInvalidAnswer)
	}
	if strings.IndexByte(answer, 0) >= 0 {
		return fmt.Errorf("%w: content contains NUL", ErrInvalidAnswer)
	}
	if len(answer) > content.MaxBytes {
		return fmt.Errorf("%w: content is %d bytes, limit %d", ErrInvalidAnswer, len(answer), content.MaxBytes)
	}
	return nil
}

func safeRequestID(identity string) bool {
	if identity == "" || len(identity) > spec.MaxRequestIDBytes {
		return false
	}
	for index := 0; index < len(identity); index++ {
		character := identity[index]
		if (character >= 'a' && character <= 'z') ||
			(character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') ||
			character == '-' || character == '_' {
			continue
		}
		return false
	}
	return true
}

func safeChoiceID(identity string) bool {
	if identity == "" || len(identity) > maxChoiceIDBytes {
		return false
	}
	for index := 0; index < len(identity); index++ {
		if identity[index] < 0x21 || identity[index] > 0x7e {
			return false
		}
	}
	return true
}

func petitionFor(record Record) (oracle.Petition, error) {
	var rendered []byte
	var err error
	system := selectionInstruction
	maxTokens := petitionMaxTokens
	if content := record.Request.Content; content != nil {
		document := contentProviderDocument{
			Instruction: record.Request.Instruction,
			Percept:     ownPercept(record.Percept),
			Content:     contentEnvelope{Format: contentFormat, MaxBytes: content.MaxBytes},
		}
		rendered, err = json.Marshal(document)
		system = contentInstruction
		maxTokens = 4 * content.MaxBytes
		if maxTokens > 4096 {
			maxTokens = 4096
		}
	} else {
		offered := make([]offeredChoice, len(record.Request.Choices))
		for index, choice := range record.Request.Choices {
			offered[index] = offeredChoice{ID: choice.ID, Description: choice.Description}
		}
		document := PolicyDocument{
			Instruction: record.Request.Instruction,
			Percept:     ownPercept(record.Percept),
			Choices:     offered,
		}
		rendered, err = json.Marshal(document)
	}
	if err != nil {
		return oracle.Petition{}, fmt.Errorf("resident: render provider input: %w", err)
	}
	petition := oracle.Petition{
		Dialogue: []oracle.Utterance{
			{Voice: oracle.VoiceSystem, Content: system},
			{Voice: oracle.VoiceSoul, Content: string(rendered)},
		},
		MaxTokens: maxTokens,
	}
	whole, err := json.Marshal(petition)
	if err != nil {
		return oracle.Petition{}, fmt.Errorf("resident: render petition: %w", err)
	}
	if len(whole) > maxPetitionBytes {
		return oracle.Petition{}, fmt.Errorf("%w: petition is %d bytes, limit %d", ErrInvalidRequest, len(whole), maxPetitionBytes)
	}
	return petition, nil
}

func hashInput(record Record, petition oracle.Petition) (spec.Hash, error) {
	domain := inputHashDomain
	switch record.Version {
	case RecordVersion:
	case ContentRecordVersion:
		domain = contentInputHashDomain
	default:
		return "", fmt.Errorf("%w: record version %d", ErrInvalidRequest, record.Version)
	}
	dialogue := make([]sealedUtterance, len(petition.Dialogue))
	for index, utterance := range petition.Dialogue {
		dialogue[index] = sealedUtterance{Voice: utterance.Voice, Content: utterance.Content}
	}
	return spec.CanonicalDigest(sealedInput{
		Domain:         domain,
		Version:        record.Version,
		RunID:          record.RunID,
		Scripture:      record.Scripture,
		Request:        ownRequest(record.Request),
		ExpectedMoment: record.ExpectedMoment,
		Percept:        ownPercept(record.Percept),
		Petition:       sealedPetition{Dialogue: dialogue, MaxTokens: petition.MaxTokens},
	})
}

func choiceByID(request Request, identity string) (Choice, bool) {
	for _, choice := range request.Choices {
		if choice.ID == identity {
			return ownChoice(choice), true
		}
	}
	return Choice{}, false
}

func buildProposal(record Record, answer string) (*spec.SubmissionEnvelope, error) {
	var verb spec.VerbID
	var targets []string
	var payload json.RawMessage
	selectedPrayer := "selected prayer"
	if instruction := record.Request.Content; instruction != nil {
		content := *instruction
		if err := content.Validate(); err != nil {
			return nil, err
		}
		if err := validateContentAnswer(content, answer); err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(struct {
			Content string `json:"content"`
		}{Content: answer})
		if err != nil {
			return nil, fmt.Errorf("resident: render content payload: %w", err)
		}
		verb = content.VerbID
		targets = append([]string(nil), content.Targets...)
		payload = encoded
		selectedPrayer = "selected content prayer"
	} else {
		choice, offered := choiceByID(record.Request, answer)
		if !offered {
			return nil, fmt.Errorf("%w: %q is not an offered choice", ErrInvalidAnswer, answer)
		}
		verb = choice.VerbID
		targets = append([]string(nil), choice.Targets...)
		payload = append(json.RawMessage(nil), choice.Payload...)
	}

	self := record.Request.SelfID
	incarnation := record.Request.IncarnationID
	epoch := record.Request.MindEpochID
	prayer := spec.Prayer{
		IntentID:      record.Request.PrayerID,
		RunID:         record.RunID,
		Origin:        spec.OriginResidentWill,
		SelfID:        &self,
		IncarnationID: &incarnation,
		MindEpochID:   &epoch,
		VerbID:        verb,
		Targets:       targets,
		Payload:       payload,
		RequestedAt:   record.ExpectedMoment,
		CausalParents: append([]spec.EventID(nil), record.Request.CausalParents...),
	}
	if err := prayer.Sanctify(); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrInvalidRequest, selectedPrayer, err)
	}
	raw, err := json.Marshal(prayer)
	if err != nil {
		return nil, fmt.Errorf("resident: render %s: %w", selectedPrayer, err)
	}
	return &spec.SubmissionEnvelope{
		Version:        spec.SubmissionEnvelopeV1,
		RequestID:      record.Request.RequestID,
		ExpectedMoment: record.ExpectedMoment,
		Prayer:         append(json.RawMessage(nil), raw...),
	}, nil
}

func sameProposal(left, right *spec.SubmissionEnvelope) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.Version == right.Version && left.RequestID == right.RequestID &&
		left.ExpectedMoment == right.ExpectedMoment && bytes.Equal(left.Prayer, right.Prayer)
}
