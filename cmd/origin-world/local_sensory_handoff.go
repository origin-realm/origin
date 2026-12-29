package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const sensoryHandoffAsk = `{"ask":"handoff"}`

var sensoryHandoffOnly = errors.New("sensory handoff read without an action")

func runLocalDecisionWithHandoff(ctx context.Context, e entry.Engine, world, history string, at *int, in io.Reader, out, errOut io.Writer, terminal bool) error {
	err := e.DecideLocalWithHandoff(ctx, world, history, at, func(offer entry.LocalHandoffOffer) ([]byte, error) {
		if offer.InspectHandoff == nil {
			return exchangeLocalDecision(ctx, in, out, offer.Card)
		}
		return localDecisionIO(ctx, func() ([]byte, error) {
			if err := writeDecisionLine(out, offer.Card); err != nil {
				return nil, err
			}
			var noticeErr error
			if terminal {
				noticeErr = showSensoryHandoffOptions(errOut, offer)
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			stream := bufio.NewReaderSize(in, entry.LocalReplyLimit+2)
			read := func() ([]byte, error) {
				reply, err := readLocalReply(stream)
				if err == nil && noticeErr != nil && requestsHandoffLeave(reply) {
					return nil, errors.New(`Could not show the consequences of leaving an item; nothing was written this run. A normal choice can omit it`)
				}
				return reply, err
			}
			reply, err := read()
			if err != nil || !isSensoryHandoffAsk(reply) {
				return reply, err
			}
			fact, err := json.Marshal(offer.InspectHandoff())
			if err != nil {
				return nil, err
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := writeDecisionLine(out, fact); err != nil {
				return nil, err
			}
			if _, err := stream.Peek(1); errors.Is(err, io.EOF) {
				return nil, sensoryHandoffOnly
			} else if err != nil {
				return nil, err
			}
			return read()
		})
	})
	if errors.Is(err, sensoryHandoffOnly) {
		return nil
	}
	return err
}

func requestsHandoffLeave(reply []byte) bool {
	var fields map[string]json.RawMessage
	return json.Unmarshal(reply, &fields) == nil && fields["leave"] != nil
}

func isSensoryHandoffAsk(reply []byte) bool {
	var compact bytes.Buffer
	return json.Compact(&compact, reply) == nil && compact.String() == sensoryHandoffAsk
}

func showSensoryHandoffOptions(out io.Writer, offer entry.LocalHandoffOffer) error {
	available := `The previous move left no small, verifiable fact for this step (unknown).`
	if len(offer.OfferedFields) > 0 {
		available = `Previous move offered: ` + strings.Join(offer.OfferedFields, ", ") + "."
	}
	if _, err := fmt.Fprintln(out, available+` Want to preview what can be sent? `+sensoryHandoffAsk+` (does not advance a step); you can also send a normal choice.`); err != nil {
		return err
	}
	if offer.LeavingAction == 0 {
		return nil
	}
	labels := make([]string, 0, len(offer.LeavingFields))
	for _, field := range offer.LeavingFields {
		switch field {
		case "choice":
			labels = append(labels, `Action (choice)`)
		case "outcome":
			labels = append(labels, `Outcome (outcome)`)
		default:
			labels = append(labels, field)
		}
	}
	example, err := json.Marshal(offer.LeavingFields[:1])
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, `After one step is answered, on this card the previous move for step %d, field %s, will be replaced by the next move.`+
		`If you want to leave something for the immediately following turn, add "leave":%s to your choice reply line and choose one of the items above; omit it to leave nothing.`+
		"Leaving an item records it with this step's ledger entry; older versions might not be able to open it.\n", offer.LeavingAction, strings.Join(labels, ", "), example)
	return err
}
