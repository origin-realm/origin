package meter

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const nanosPerUSD int64 = 1_000_000_000

type Quote struct {
	RateVersion      string `json:"rate_version"`
	EstimatedNanoUSD int64  `json:"estimated_nano_usd"`
	ReserveNanoUSD   int64  `json:"reserve_nano_usd"`
	LimitNanoUSD     int64  `json:"limit_nano_usd"`
	Currency         string `json:"currency"`
}

type Answer struct {
	Text          string
	ChargeNanoUSD int64
	Reused        bool
}

var (
	ErrBudget    = errors.New("insufficient budget")
	ErrUncertain = errors.New("the previous request has no complete receipt; the reservation remains held and the request will not be resent")
	ErrBusy      = errors.New("another process is using the budget ledger")
)

// Rejection proves that the service declined the request or that no
// connection was made. Other errors cannot release a durable reservation.
type Rejection struct {
	Status     int   `json:"status"`
	RetryAt    int64 `json:"retry_at,omitempty"` // absolute Unix seconds
	BeforeSend bool  `json:"before_send,omitempty"`
}

func (r Rejection) Error() string {
	if r.BeforeSend {
		return "no connection was established; the request was not sent"
	}
	return fmt.Sprintf("service declined the request (HTTP %d)", r.Status)
}

func (r Rejection) valid() bool {
	if r.BeforeSend {
		return r.Status == 0 && r.RetryAt > 0
	}
	return (r.Status == 400 || r.Status == 429) && r.RetryAt >= 0
}

func digest(text string) string     { return digestBytes([]byte(text)) }
func digestBytes(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

var safeLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)
var environmentName = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]{0,95}$`)
var dollarText = regexp.MustCompile(`^[0-9]{1,8}(\.[0-9]{1,9})?$`)

// ParseUSD reads a nonnegative dollar limit as whole nanodollars.
func ParseUSD(value string) (int64, error) {
	if !dollarText.MatchString(value) {
		return 0, errors.New("limit_usd must be a nonnegative decimal with at most nine fractional digits")
	}
	whole, frac, _ := strings.Cut(value, ".")
	dollars, _ := strconv.ParseInt(whole, 10, 64)
	nanos, _ := strconv.ParseInt(frac+strings.Repeat("0", 9-len(frac)), 10, 64)
	return dollars*nanosPerUSD + nanos, nil
}

func formatUSD(n int64) string {
	return fmt.Sprintf("$%d.%09d", n/nanosPerUSD, n%nanosPerUSD)
}

func readBoundedFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("expected a regular file within the size limit")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err == nil && int64(len(raw)) > limit {
		err = errors.New("input exceeds size limit")
	}
	return raw, err
}

func strictJSON(raw []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("unexpected data after JSON object")
	}
	return nil
}

var credentialPattern = regexp.MustCompile(`(?i)(sk-(ant-|proj-)?[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9]{20,}|eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}|-----BEGIN [A-Z ]*PRIVATE KEY-----)`)

// Skip the regexp only if none of its mandatory prefixes can occur. The
// regexp still decides what matches, including on non-ASCII input. Go's
// case-folding also matches Kelvin sign to k and long s to s.
func mayContainCredential(text string) bool {
	folded := strings.ReplaceAll(strings.ToLower(text), "ſ", "s")
	for _, prefix := range [...]string{"sk-", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "eyj", "-----begin "} {
		if strings.Contains(folded, prefix) {
			return true
		}
	}
	return false
}

func isCredential(text, key string) bool {
	if mayContainCredential(text) && credentialPattern.MatchString(text) {
		return true
	}
	if key == "" {
		return false
	}
	for _, variant := range []string{
		key, url.QueryEscape(key), url.PathEscape(key),
		base64.StdEncoding.EncodeToString([]byte(key)), base64.RawURLEncoding.EncodeToString([]byte(key)),
	} {
		if strings.Contains(text, variant) {
			return true
		}
	}
	return false
}
