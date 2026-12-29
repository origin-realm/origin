package resident

import (
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/nous/oracle"
)

// ParsePolicyDocument decodes the selection petition emitted by the resident
// adapter, not a content petition. The returned document owns its data. This
// checks the provider-facing representation, not authorization or provenance.
func ParsePolicyDocument(petition *oracle.Petition) (PolicyDocument, error) {
	var document PolicyDocument
	if petition == nil || len(petition.Dialogue) != 2 || len(petition.Metadata) != 0 ||
		petition.Dialogue[0] != (oracle.Utterance{Voice: oracle.VoiceSystem, Content: selectionInstruction}) ||
		petition.Dialogue[1].Voice != oracle.VoiceSoul {
		return PolicyDocument{}, fmt.Errorf("%w: expected a resident selection petition", ErrInvalidRequest)
	}
	text := petition.Dialogue[1].Content
	if err := json.Unmarshal([]byte(text), &document); err != nil {
		return PolicyDocument{}, fmt.Errorf("%w: decode selection document: %w", ErrInvalidRequest, err)
	}
	// Round-trip the same wire type the renderer uses. An added field (including
	// content), duplicate field, or omitted field is not part of that document.
	rendered, err := json.Marshal(document)
	if err != nil || string(rendered) != text {
		return PolicyDocument{}, fmt.Errorf("%w: expected the rendered selection document", ErrInvalidRequest)
	}
	if len(document.Choices) == 0 || len(document.Choices) > maxChoices {
		return PolicyDocument{}, fmt.Errorf("%w: selection choice count is outside 1..%d", ErrInvalidRequest, maxChoices)
	}
	seen := make(map[string]struct{}, len(document.Choices))
	for _, choice := range document.Choices {
		if _, duplicate := seen[choice.ID]; duplicate || !safeChoiceID(choice.ID) {
			return PolicyDocument{}, fmt.Errorf("%w: selection has an invalid or duplicate choice ID", ErrInvalidRequest)
		}
		seen[choice.ID] = struct{}{}
	}
	return document, nil
}
