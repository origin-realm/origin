package meter

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const accountVersion = 1

var recordName = regexp.MustCompile(`^[a-f0-9]{64}\.(reserve|answer)\.json$`)
var signature = regexp.MustCompile(`^[a-f0-9]{64}$`)
var errAccount = errors.New("budget ledger is missing or damaged, or cannot be read or written: stop dispatching requests; restore it from a complete backup; do not delete it")

type reservation struct {
	Version int    `json:"version"`
	Slot    string `json:"slot"`
	Request string `json:"request"`
	Quote   Quote  `json:"quote"`
}

type settlement struct {
	Version     int    `json:"version"`
	Reservation string `json:"reservation_sha256"`
	Charge      int64  `json:"charge_nano_usd"`
	// Never stores prompt, endpoint, credentials, or an error response.
	Text       string     `json:"text"`
	TextDigest string     `json:"text_sha256"`
	Rejection  *Rejection `json:"rejection,omitempty"`
}

func (s settlement) valid() bool {
	if s.Rejection != nil {
		return s.Charge == 0 && s.Text == "" && s.TextDigest == "" && s.Rejection.valid()
	}
	return s.TextDigest == digest(s.Text) && safeMeteredText(s.Text)
}

type requestRecord struct {
	reservation reservation
	settlement  *settlement
}

func readRecord(path string, result any) ([]byte, error) {
	raw, err := readBoundedFile(path, 4*maxMeteredAnswer)
	if err != nil || strictJSON(raw, result) != nil {
		return nil, errAccount
	}
	return raw, nil
}

func readAccount(dir string) (map[string]requestRecord, int64, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, errAccount
	}
	records := make(map[string]requestRecord)
	answers := make(map[string]bool)
	for _, file := range files {
		name := file.Name()
		// A process can die after syncing a temporary file, but never sends
		// until the final reserve name exists.
		if name == "account.lock" || strings.HasPrefix(name, ".account-tmp-") {
			continue
		}
		if !recordName.MatchString(name) {
			return nil, 0, errAccount
		}
		slot, _, _ := strings.Cut(name, ".")
		if strings.HasSuffix(name, ".answer.json") {
			answers[slot] = true
			continue
		}
		var reserve reservation
		raw, err := readRecord(filepath.Join(dir, name), &reserve)
		if err != nil || reserve.Version != accountVersion || reserve.Slot != slot ||
			!signature.MatchString(reserve.Request) || !safeLabel.MatchString(reserve.Quote.RateVersion) ||
			reserve.Quote.Currency != "USD" || reserve.Quote.ReserveNanoUSD < 0 ||
			reserve.Quote.ReserveNanoUSD > reserve.Quote.LimitNanoUSD ||
			reserve.Quote.EstimatedNanoUSD < 0 ||
			reserve.Quote.EstimatedNanoUSD > reserve.Quote.ReserveNanoUSD {
			return nil, 0, errAccount
		}
		record := requestRecord{reservation: reserve}
		var paid settlement
		answerPath := filepath.Join(dir, slot+".answer.json")
		if _, err := os.Lstat(answerPath); err == nil {
			_, err = readRecord(answerPath, &paid)
			if err != nil || paid.Version != accountVersion || paid.Reservation != digestBytes(raw) ||
				paid.Charge < 0 || paid.Charge > reserve.Quote.ReserveNanoUSD ||
				!paid.valid() {
				return nil, 0, errAccount
			}
			record.settlement = &paid
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, 0, errAccount
		}
		records[slot] = record
	}
	for slot := range answers {
		if _, exists := records[slot]; !exists {
			return nil, 0, errAccount
		}
	}
	var total int64
	for _, record := range records {
		exposure := record.reservation.Quote.ReserveNanoUSD
		if record.settlement != nil {
			exposure = record.settlement.Charge
		}
		if exposure > math.MaxInt64-total {
			return nil, 0, errAccount
		}
		total += exposure
	}
	return records, total, nil
}

func writeRecord(dir, name string, value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, errAccount
	}
	file, err := os.CreateTemp(dir, ".account-tmp-")
	if err != nil {
		return nil, errAccount
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(raw)
	syncErr := file.Sync()
	closeErr := file.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return nil, errAccount
	}
	if err := publishBudgetFile(file.Name(), filepath.Join(dir, name)); err != nil {
		return nil, errAccount
	}
	return raw, nil
}
