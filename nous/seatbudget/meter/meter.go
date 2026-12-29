package meter

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/origin-realm/origin/chronos"
)

// Meter shares the seat account's reserve/answer format with transports that
// own their message format and pricing. Send must make at most one dispatch.
// Pass an opaque SHA-256 of the entire outbound request, never the payload.
type Meter struct {
	dir   string
	limit int64
}

type Totals struct {
	SettledNanoUSD, HeldNanoUSD int64
	Settled, Unknown, Rejected  int
}

type MeteredAnswer struct {
	Answer
	ReservedNanoUSD int64
}

func OpenMeter(dir, limitUSD string) (*Meter, error) {
	limit, err := ParseUSD(limitUSD)
	if err != nil {
		return nil, err
	}
	return &Meter{dir: dir, limit: limit}, nil
}

func (m *Meter) existingAccount() (map[string]requestRecord, error) {
	records, _, err := readAccount(m.dir)
	if errors.Is(err, errAccount) {
		if _, statErr := os.Stat(m.dir); errors.Is(statErr, os.ErrNotExist) {
			return nil, nil
		}
	}
	return records, err
}

// Lookup reads a durable result without reserving money or dispatching.
// An existing reservation with no settlement returns ErrUncertain.
func (m *Meter) Lookup(id string) (MeteredAnswer, bool, error) {
	records, err := m.existingAccount()
	if err != nil {
		return MeteredAnswer{}, false, err
	}
	previous, ok := records[digest(id)]
	if !ok {
		return MeteredAnswer{}, false, nil
	}
	answer, err := previous.answer()
	return answer, true, err
}

func (r requestRecord) answer() (MeteredAnswer, error) {
	reserved := r.reservation.Quote.ReserveNanoUSD
	if r.settlement == nil {
		return MeteredAnswer{ReservedNanoUSD: reserved}, ErrUncertain
	}
	if r.settlement.Rejection != nil {
		return MeteredAnswer{ReservedNanoUSD: reserved}, *r.settlement.Rejection
	}
	return MeteredAnswer{Answer{r.settlement.Text, r.settlement.Charge, true}, reserved}, nil
}

func (m *Meter) Totals() (Totals, error) {
	records, err := m.existingAccount()
	if err != nil {
		return Totals{}, err
	}
	var total Totals
	for _, record := range records {
		if record.settlement == nil {
			total.Unknown++
			total.HeldNanoUSD += record.reservation.Quote.ReserveNanoUSD
		} else if record.settlement.Rejection != nil {
			total.Rejected++
		} else {
			total.Settled++
			total.SettledNanoUSD += record.settlement.Charge
		}
	}
	return total, nil
}

func (m *Meter) Exchange(ctx context.Context, id, request string, reserve int64, version string,
	send func(context.Context) (string, int64, error)) (_ MeteredAnswer, err error) {
	if id == "" || !signature.MatchString(request) || reserve <= 0 || reserve > math.MaxInt64/2 ||
		!safeLabel.MatchString(version) || send == nil {
		return MeteredAnswer{}, errors.New("invalid metered request")
	}
	if err := ctx.Err(); err != nil {
		return MeteredAnswer{}, err
	}
	if err := os.MkdirAll(m.dir, 0700); err != nil {
		return MeteredAnswer{}, errAccount
	}
	lock, err := chronos.OpenPersistentLedger(filepath.Join(m.dir, "account.lock"))
	if errors.Is(err, chronos.ErrJournalOwned) {
		return MeteredAnswer{}, ErrBusy
	}
	if err != nil {
		return MeteredAnswer{}, errAccount
	}
	defer func() { err = errors.Join(err, lock.Release()) }()
	records, exposure, err := readAccount(m.dir)
	if err != nil {
		return MeteredAnswer{}, err
	}
	slot := digest(id)
	if previous, ok := records[slot]; ok {
		if previous.reservation.Request != request {
			return MeteredAnswer{}, errors.New("request ID already bound to different input")
		}
		return previous.answer()
	}
	if exposure >= m.limit || reserve > m.limit-exposure {
		return MeteredAnswer{}, fmt.Errorf("%w (committed %s, required reservation %s, limit %s)",
			ErrBudget, formatUSD(exposure), formatUSD(reserve), formatUSD(m.limit))
	}
	quote := Quote{RateVersion: version, ReserveNanoUSD: reserve, LimitNanoUSD: m.limit, Currency: "USD"}
	raw, err := writeRecord(m.dir, slot+".reserve.json", reservation{accountVersion, slot, request, quote})
	if err != nil {
		return MeteredAnswer{}, err
	}
	text, charge, err := send(ctx)
	a := MeteredAnswer{ReservedNanoUSD: reserve}
	var rejected Rejection
	if errors.As(err, &rejected) && rejected.valid() && text == "" && charge == 0 {
		declined := settlement{Version: accountVersion, Reservation: digestBytes(raw), Rejection: &rejected}
		if _, writeErr := writeRecord(m.dir, slot+".answer.json", declined); writeErr != nil {
			return a, errors.Join(ErrUncertain, writeErr)
		}
		return a, rejected
	}
	if err != nil || charge < 0 || charge > reserve || !safeMeteredText(text) {
		return a, ErrUncertain
	}
	paid := settlement{Version: accountVersion, Reservation: digestBytes(raw), Charge: charge, Text: text, TextDigest: digest(text)}
	if _, err := writeRecord(m.dir, slot+".answer.json", paid); err != nil {
		return a, errors.Join(ErrUncertain, err)
	}
	a.Answer = Answer{Text: text, ChargeNanoUSD: charge}
	return a, nil
}

const maxMeteredAnswer = 4 << 20

func safeMeteredText(text string) bool {
	return len(text) > 0 && len(text) <= maxMeteredAnswer && utf8.ValidString(text) && !isCredential(text, "")
}

// ContainsCredential reports strings the account would never store.
func ContainsCredential(text, accountKey string) bool { return isCredential(text, accountKey) }
