package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/origin-realm/origin/kosmos/aions/metron"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/proto/spec"
)

type answerDesk struct {
	input    *bufio.Reader
	prompts  io.Writer
	requests int
}

type deskDevice struct {
	self    spec.SelfID
	answers *answerDesk
}

func (*deskDevice) Name() string                  { return "metron-local-desk" }
func (*deskDevice) Awaken(context.Context) error  { return nil }
func (*deskDevice) Silence(context.Context) error { return nil }
func (*deskDevice) CommuneStream(context.Context, *oracle.Petition) (<-chan oracle.Fragment, error) {
	return nil, errors.New("the desk uses synchronous communion")
}

type contentOffer struct {
	Format   string `json:"format"`
	MaxBytes int    `json:"max_bytes"`
}

type deskChoice struct {
	ID          string `json:"id"`
	Description string `json:"description"`
}

func (device *deskDevice) Commune(ctx context.Context, petition *oracle.Petition) (*oracle.Revelation, error) {
	desk := device.answers
	desk.requests++
	if len(petition.Dialogue) != 2 || petition.Dialogue[0].Voice != oracle.VoiceSystem || petition.Dialogue[1].Voice != oracle.VoiceSoul {
		return nil, errors.New("unexpected resident petition")
	}
	var offer struct {
		Instruction string        `json:"instruction"`
		Percept     spec.Percept  `json:"percept"`
		Choices     []deskChoice  `json:"choices"`
		Content     *contentOffer `json:"content"`
	}
	if err := json.Unmarshal([]byte(petition.Dialogue[1].Content), &offer); err != nil {
		return nil, fmt.Errorf("read resident petition: %w", err)
	}
	if offer.Percept.SelfID != device.self || (offer.Content == nil) == (len(offer.Choices) == 0) {
		return nil, errors.New("resident petition has the wrong standing or answer shape")
	}
	if offer.Content != nil && (offer.Content.Format != "utf-8-text" || offer.Content.MaxBytes < 1 || offer.Content.MaxBytes > metron.ReportMaxBytes) {
		return nil, errors.New("resident petition has an unsupported content bound")
	}
	var instruction struct {
		Task json.RawMessage `json:"task"`
	}
	if err := json.Unmarshal([]byte(offer.Instruction), &instruction); err != nil || len(instruction.Task) == 0 {
		return nil, errors.New("resident petition lacks its authored task")
	}
	prompt := struct {
		Request     int                `json:"request"`
		Resident    spec.SelfID        `json:"resident"`
		WorldTime   spec.WorldMoment   `json:"world_time"`
		Task        json.RawMessage    `json:"task"`
		Observation json.RawMessage    `json:"observation"`
		Choices     []deskChoice       `json:"choices,omitempty"`
		Content     *contentOffer      `json:"content,omitempty"`
	}{
		Request: desk.requests, Resident: device.self, WorldTime: offer.Percept.WorldTime,
		Task: instruction.Task, Observation: offer.Percept.Observation, Choices: offer.Choices, Content: offer.Content,
	}
	encoder := json.NewEncoder(desk.prompts)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(prompt); err != nil {
		return nil, fmt.Errorf("write desk prompt: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// LF and CRLF delimit an answer. EOF is not a delimiter: an abruptly
	// truncated line must not become a partial publication or report.
	line, err := desk.input.ReadSlice('\n')
	if err != nil {
		switch {
		case errors.Is(err, io.EOF):
			return nil, fmt.Errorf("%w: EOF before one complete answer line", oracle.ErrCompletionRefused)
		case errors.Is(err, bufio.ErrBufferFull):
			return nil, fmt.Errorf("%w: answer line exceeds the desk limit", oracle.ErrCompletionRefused)
		default:
			return nil, fmt.Errorf("read answer: %w", err)
		}
	}
	answer := strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r")
	if offer.Content != nil {
		if err := metron.ExactContent(answer, offer.Content.MaxBytes); err != nil {
			return nil, fmt.Errorf("%w: %v", oracle.ErrCompletionRefused, err)
		}
		return &oracle.Revelation{Content: answer}, nil
	}
	for _, choice := range offer.Choices {
		if answer == choice.ID {
			return &oracle.Revelation{Content: answer}, nil
		}
	}
	return nil, fmt.Errorf("%w: answer must be exactly one offered choice ID", oracle.ErrCompletionRefused)
}
