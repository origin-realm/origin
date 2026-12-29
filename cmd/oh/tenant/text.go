package tenant

import (
	"context"
	"unicode"
	"unicode/utf8"

	"github.com/origin-realm/origin/internal/tenantprompt"
)

const (
	textOutputTokens   = 128
	maxTextAnswerBytes = 512
)

// TextInput contains only the question and material the caller independently
// authorized. The tenant never looks up an original or its upstreams.
type TextInput struct {
	Question  string   `json:"question"`
	Original  string   `json:"original"`
	Upstreams []string `json:"upstreams"`
}

// AnswerText makes one fresh completion request using the caller's exact data.
// It refuses malformed output rather than changing it.
func (c Client) AnswerText(ctx context.Context, in TextInput) (string, error) {
	data, err := tenantprompt.Build(in.Question, in.Original, in.Upstreams)
	if err != nil {
		return "", err
	}
	return c.completePrompt(ctx, tenantprompt.System, data, textOutputTokens, printableTextAnswer)
}

// ValidateTextInput checks the same context budget and encoding used by
// AnswerText, including the JSON escaping and system instructions.
func ValidateTextInput(in TextInput) error {
	_, err := tenantprompt.Build(in.Question, in.Original, in.Upstreams)
	return err
}

// ValidateTextAnswer checks the original answer bytes for a single printable
// UTF-8 line. It neither trims outer spaces nor applies Unicode normalization.
func ValidateTextAnswer(s string) error {
	if !printableTextAnswer(s) {
		return errReply
	}
	return nil
}

func printableTextAnswer(s string) bool {
	if !unformattedAnswer(s, maxTextAnswerBytes) || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}
