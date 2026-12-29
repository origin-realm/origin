package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

type terminalExpectation struct {
	deeds       int
	historyHash spec.Hash
}

func parseTerminalExpectation(value string) (*terminalExpectation, error) {
	count, seal, separated := strings.Cut(value, "@")
	deeds, err := strconv.Atoi(count)
	if !separated || err != nil || deeds <= 0 || strconv.Itoa(deeds) != count || !isCanonicalSHA256(seal) {
		return nil, errors.New("expected terminal must be a positive decimal deed count followed by @sha256: and 64 lowercase hexadecimal digits")
	}
	return &terminalExpectation{deeds: deeds, historyHash: spec.Hash(seal)}, nil
}

func isCanonicalSHA256(seal string) bool {
	digits, ok := strings.CutPrefix(seal, "sha256:")
	if !ok || len(digits) != hex.EncodedLen(sha256.Size) || digits != strings.ToLower(digits) {
		return false
	}
	_, err := hex.DecodeString(digits)
	return err == nil
}

const (
	terminalMatched         = "matched"
	terminalCountMismatch   = "deed_count_mismatch"
	terminalHistoryMismatch = "history_hash_mismatch"
)

type terminalComparison struct {
	Status        string    `json:"status"`
	HistorySHA256 spec.Hash `json:"history_sha256,omitempty"`
}

func (e terminalExpectation) compare(raised *chronos.Ledger, replayed int) (*terminalComparison, error) {
	if replayed != e.deeds {
		return &terminalComparison{Status: terminalCountMismatch}, nil
	}
	seal, err := spec.CanonicalDigest(raised.Deeds())
	if err != nil {
		return nil, errors.New("cannot seal the replayed history for the expected terminal comparison")
	}
	status := terminalMatched
	if seal != e.historyHash {
		status = terminalHistoryMismatch
	}
	return &terminalComparison{Status: status, HistorySHA256: seal}, nil
}
