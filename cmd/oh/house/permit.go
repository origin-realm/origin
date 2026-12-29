package house

// A real counter volume opens only with a permit kept outside the repository.
// Every item must match what is here now, and one permit serves one volume.

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/lab00/counter"
	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
)

type permit struct {
	Volume   string `json:"volume"`
	Number   string `json:"number,omitempty"` // tells apart permits for the four main volumes
	GoJudge  string `json:"go_judge"`
	PyJudge  string `json:"python_judge"`
	Table    string `json:"table_sha256"`
	CapUSD   string `json:"cap_usd"`
	Until    string `json:"until"`
	SignedBy string `json:"signed_by"`
}

var errNoPermit = errors.New("live Counter mode requires --permit pointing to a permit.json outside the repository (volume, number, go_judge, python_judge, table_sha256, cap_usd, until, signed_by)")

// admit checks the permit against this open and returns what marks it used. It
// writes and sends nothing itself.
func (h *host) admit(machines []counterMachine, limit string) (func() error, error) {
	if h.permit == "" {
		return nil, errNoPermit
	}
	raw, err := os.ReadFile(h.permit)
	if err != nil {
		return nil, fmt.Errorf("cannot read the permit: %w", err)
	}
	var p permit
	strict := json.NewDecoder(bytes.NewReader(raw))
	strict.DisallowUnknownFields()
	if err := strict.Decode(&p); err != nil {
		return nil, fmt.Errorf("invalid permit: %w", err)
	}
	table, err := os.ReadFile(h.machines)
	if err != nil {
		return nil, errors.New("provide --machines every time you open a live volume so the exam table can be checked")
	}
	listed, err := readMachines(h.machines, h.book)
	if err != nil {
		return nil, err
	}
	top, errTop := seatbudget.ParseUSD(p.CapUSD)
	asked, errAsked := seatbudget.ParseUSD(limit)
	until, errUntil := time.ParseInLocation("2006-01-02T15:04", p.Until, time.Local)
	stop, errStop := time.ParseInLocation("2006-01-02T15:04", h.deadline, time.Local)
	same := func(given, built string) bool { return len(given) >= 8 && strings.HasPrefix(built, given) }
	for _, item := range []struct {
		name string
		ok   bool
	}{
		{"volume (warmup or main; the volume directory name must start with it)", (p.Volume == "warmup" || p.Volume == "main") && strings.HasPrefix(filepath.Base(h.dir), p.Volume)},
		{"Go judge commit; this build uses " + counter.GoJudgeCommit, same(p.GoJudge, counter.GoJudgeCommit)},
		{"Python judge commit; this build uses " + counter.PyJudgeCommit, same(p.PyJudge, counter.PyJudgeCommit)},
		{"exam table SHA-256", p.Table == fmt.Sprintf("%x", sha256.Sum256(table)) && slices.Equal(listed, machines)},
		{"US dollar cap", errTop == nil && errAsked == nil && asked <= top},
		{"expiry (the permit must still be valid and --deadline must not be later than expiry)", errUntil == nil && errStop == nil && !stop.After(until) && time.Now().Before(until)},
		{"signer", strings.TrimSpace(p.SignedBy) != ""},
	} {
		if !item.ok {
			return nil, fmt.Errorf("permit does not authorize this volume: %s", item.name)
		}
	}
	// The mark lives with the account, not the volume; reformatting the file
	// does not make it a new permit.
	canonical, _ := json.Marshal(p)
	ref := bridge.DigestBytes(canonical)
	home, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	mark := filepath.Join(home, "origin-oh", "used-permits", strings.TrimPrefix(string(ref), "sha256:"))
	mine := slices.ContainsFunc(h.log.rows, func(e event) bool { return e.Kind == "permit" && e.Ref == ref })
	if slices.ContainsFunc(h.log.rows, func(e event) bool { return e.Kind == "permit" && e.Ref != ref }) {
		return nil, errors.New("this volume was opened under a different permit; resume with the original permit")
	}
	holder, err := os.ReadFile(mark)
	switch {
	case err == nil && !(mine && string(holder) == h.dir):
		return nil, fmt.Errorf("this permit was already used for volume %s and cannot open another", holder)
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	return func() error {
		if mine {
			return nil
		}
		if err := errors.Join(os.MkdirAll(filepath.Dir(mark), 0700), os.WriteFile(mark, []byte(h.dir), 0600)); err != nil {
			return err
		}
		return h.log.add(event{Kind: "permit", Ref: ref, Reason: p.SignedBy})
	}, nil
}
