package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"

	"github.com/origin-realm/origin/proto/spec"
)

// DeriveEventID binds an executor event to its run, causes, prayer, kind,
// adjudication, and world moment.
func DeriveEventID(
	run spec.RunID,
	parents []spec.EventID,
	prayer spec.PrayerID,
	eventType string,
	adjudication string,
	moment spec.WorldMoment,
) (spec.EventID, error) {
	if run == "" || eventType == "" || adjudication == "" {
		return "", errors.New("kernel: event identity refuses an empty run, type, or adjudication")
	}
	ordered, err := canonicalParents(parents)
	if err != nil {
		return "", err
	}
	encoded, err := spec.EncodeFields(
		string(run), joinEventIDs(ordered), string(prayer), eventType,
		adjudication, strconv.FormatUint(uint64(moment), 10),
	)
	if err != nil {
		return "", fmt.Errorf("kernel: event identity: %w", err)
	}
	sum := sha256.Sum256(encoded)
	return spec.EventID(hex.EncodeToString(sum[:])), nil
}

func deriveDriverPrayerID(run spec.RunID, driver spec.DriverID, moment spec.WorldMoment) (spec.PrayerID, error) {
	if run == "" || driver == "" {
		return "", errors.New("kernel: driver prayer identity refuses an empty run or driver")
	}
	encoded, err := spec.EncodeFields(string(driver), strconv.FormatUint(uint64(moment), 10))
	if err != nil {
		return "", fmt.Errorf("kernel: driver prayer identity: %w", err)
	}
	sum := sha256.Sum256(encoded)
	return spec.PrayerID(hex.EncodeToString(sum[:])), nil
}

func canonicalParents(parents []spec.EventID) ([]spec.EventID, error) {
	ordered := append([]spec.EventID(nil), parents...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	for index, parent := range ordered {
		if parent == "" {
			return nil, errors.New("kernel: causal parents contain an empty event")
		}
		if index > 0 && parent == ordered[index-1] {
			return nil, fmt.Errorf("kernel: causal parent %q is repeated", parent)
		}
	}
	return ordered, nil
}

func joinEventIDs(events []spec.EventID) string {
	if len(events) == 0 {
		return ""
	}
	size := len(events) - 1
	for _, event := range events {
		size += len(event)
	}
	joined := make([]byte, 0, size)
	for index, event := range events {
		if index > 0 {
			joined = append(joined, ',')
		}
		joined = append(joined, event...)
	}
	return string(joined)
}
