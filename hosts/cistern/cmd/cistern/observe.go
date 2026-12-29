package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"

	cistern "github.com/origin-realm/origin/hosts/cistern"
)

const (
	maxObservePageCount = 256
	maxObservePageBytes = 1 << 20
)

// observationReport names the verified world and one historical delivery. It
// grants neither current recall rights nor evidence of a provider consuming it.
type observationReport struct {
	RunID     spec.RunID                  `json:"run_id"`
	Scripture spec.Hash                   `json:"scripture"`
	Delivery  genesis.ObservationDelivery `json:"delivery"`
}

func checkObserveArguments(configuration options) error {
	if !configuration.trustedOperator {
		return errors.New("observe requires -trusted-operator: an attestation of local historical access, not authentication")
	}
	type fieldValue struct{ name, value string }
	fields := []fieldValue{{"aion", configuration.aion}, {"journal", configuration.journal}}
	switch {
	case configuration.handoff:
		fields = append(fields, fieldValue{"attempts", configuration.attempts})
	case configuration.deliveryPage:
		if configuration.pageLimit < 1 || configuration.pageLimit > maxObservePageCount ||
			configuration.pageBytes < 1 || configuration.pageBytes > maxObservePageBytes {
			return fmt.Errorf("observe page requires -limit in 1..%d and -max-bytes in 1..%d", maxObservePageCount, maxObservePageBytes)
		}
	default:
		fields = append(fields, fieldValue{"delivery", configuration.delivery}, fieldValue{"self", configuration.self})
	}
	for _, field := range fields {
		if strings.TrimSpace(field.value) == "" {
			return fmt.Errorf("observe requires nonempty -%s", field.name)
		}
		if (field.name == "delivery" || field.name == "self") && strings.TrimSpace(field.value) != field.value {
			return fmt.Errorf("observe -%s must be an exact identity without surrounding whitespace", field.name)
		}
	}
	return nil
}

func parseObserveCursor(raw string) (resident.JournalDeliveryCursor, error) {
	var cursor resident.JournalDeliveryCursor
	invalid := errors.New("-after requires a versioned delivery cursor from a prior page; omit -after to start a new read")
	fields := map[string]any{"run_id": &cursor.RunID, "scripture": &cursor.Scripture, "self_id": &cursor.SelfID,
		"delivery_event_id": &cursor.DeliveryEventID, "v": &cursor.Version, "prefix_root": &cursor.PrefixRoot,
		"position": &cursor.Position, "payload_digest": &cursor.PayloadDigest}
	decoder := json.NewDecoder(strings.NewReader(raw))
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return resident.JournalDeliveryCursor{}, invalid
	}
	for decoder.More() {
		key, err := decoder.Token()
		name, _ := key.(string)
		field, known := fields[name]
		if err != nil || !known || decoder.Decode(field) != nil {
			return resident.JournalDeliveryCursor{}, invalid
		}
		delete(fields, name)
	}
	closing, err := decoder.Token()
	if err != nil || closing != json.Delim('}') || len(fields) != 0 || decoder.Decode(new(any)) != io.EOF ||
		cursor.Validate() != nil {
		return resident.JournalDeliveryCursor{}, invalid
	}
	return cursor, nil
}

// readObservation preserves the history gate's error before DeliveryAt performs
// its exact lookup. History's nil refusal must not become ErrNoPercept. The
// caller owns a quiescent runtime: no world advancement occurs between reads.
func readObservation(runtime *kernel.Runtime, self spec.SelfID, event spec.EventID) (observationReport, error) {
	if _, err := runtime.ReadHistoryPage(kernel.HistoryPageRequest{Limit: 1}); err != nil {
		return observationReport{}, fmt.Errorf("observe: history unavailable: %w", err)
	}
	delivery, err := resident.DeliveryAt(runtime, self, event)
	if err != nil {
		return observationReport{}, fmt.Errorf("observe: delivery %q for %q in this verified history: %w", event, self, err)
	}
	return observationReport{RunID: runtime.Run(), Scripture: runtime.Scripture(), Delivery: delivery}, nil
}

func observe(configuration options) (err error) {
	if err := checkObserveArguments(configuration); err != nil {
		return err
	}
	var answer any
	kind := "delivery"
	switch {
	case configuration.handoff:
		kind = "handoff"
		answer, err = readHandoff(configuration)
	case configuration.deliveryPage:
		answer, err = readObservationPage(configuration)
	default:
		raised, fresh, _, reopenErr := replayVerified(configuration)
		if reopenErr != nil {
			return reopenErr
		}
		defer func() { err = errors.Join(err, raised.Release()) }()
		answer, err = readObservation(fresh, spec.SelfID(configuration.self), spec.EventID(configuration.delivery))
		// Release before the sink sees success, including a sink that
		// reopens the same journal.
		err = errors.Join(err, raised.Release())
	}
	if err != nil {
		return err
	}
	raw, err := spec.CanonicalBytes(answer)
	if err != nil {
		return err
	}
	record := append(raw, '\n')
	written, err := configuration.report.Write(record)
	if err != nil {
		return fmt.Errorf("observe: publish %s: %w", kind, err)
	}
	if written != len(record) {
		return fmt.Errorf("observe: publish %s: %w: wrote %d of %d bytes", kind, io.ErrShortWrite, written, len(record))
	}
	return nil
}

func readObservationPage(configuration options) (resident.JournalDeliveryPage, error) {
	history, err := openObservationHistory(configuration)
	if err != nil {
		// Verification diagnostics can contain private world state.
		return resident.JournalDeliveryPage{}, errors.New("could not verify the closed world journal")
	}
	page, err := resident.ReadJournalDeliveries(configuration.context, history, cistern.KeeperSelf, configuration.afterDelivery,
		configuration.pageLimit, configuration.pageBytes)
	if configuration.afterDelivery != (resident.JournalDeliveryCursor{}) && (errors.Is(err, resident.ErrConflict) ||
		errors.Is(err, resident.ErrNoPercept) || errors.Is(err, chronos.ErrRetainedPageCursor)) {
		return resident.JournalDeliveryPage{}, errors.New("delivery cursor does not match the verified keeper history")
	}
	return page, err
}

func openObservationHistory(configuration options) (*kernel.VerifiedJournalHistory, error) {
	_, history, err := openObservationSnapshot(configuration)
	return history, err
}

func openObservationSnapshot(configuration options) (*kernel.Runtime, *kernel.VerifiedJournalHistory, error) {
	aion, err := summon(configuration.aion)
	if err != nil {
		return nil, nil, err
	}
	fresh, err := kernel.NewRuntime(aion, cistern.AionRun, cistern.KeeperSelf, cistern.Bindings())
	if err != nil {
		return nil, nil, err
	}
	history, err := kernel.OpenVerifiedJournalHistory(configuration.journal, fresh)
	return fresh, history, err
}
