package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/cmd/oh/house"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

func (cmd command) handoff(ctx context.Context) error {
	s, _, err := cmd.stage(ctx, false)
	if err != nil {
		return err
	}
	if why := s.HistoricalRefusal(); why != "" {
		return fmt.Errorf("Cannot prepare the handoff: %s", why)
	}
	residentBoundary, err := resident.Check(ctx, cmd.dir, s)
	if err != nil {
		return err
	}
	var current oh.Record
	for _, record := range s.Log {
		if record.Rejection == "" && record.Entry.Question != nil {
			current = record
		}
	}
	if current.Step == 0 {
		return errors.New("There is no admitted question to hand off")
	}
	var history []oh.Record
	for _, record := range s.Log {
		if record.Rejection == "" && record.Step != current.Step {
			history = append(history, record)
		}
	}
	p := struct {
		Digest   string      `json:"volumeDigest"`
		Current  oh.Record   `json:"latestQuestion"`
		History  []oh.Record `json:"history,omitempty"`
		Archived []int       `json:"omittedSteps,omitempty"`
		Resident string      `json:"residentEvidence,omitempty"`
	}{Digest: s.Digest, Current: current, Resident: residentBoundary}
	encode := func(kept []oh.Record, omitted []int) ([]byte, error) {
		p.History, p.Archived = kept, omitted
		wire, err := json.Marshal(p)
		return append(wire, '\n'), err
	}
	kept, omitted, err := house.FitHandoff(history, func(r oh.Record) (oh.Record, error) { return r, nil },
		func(r oh.Record) int { return r.Step }, encode)
	if err != nil {
		return err
	}
	wire, err := encode(kept, omitted)
	if err != nil {
		return err
	}
	_, err = cmd.stdout.Write(wire)
	return err
}
