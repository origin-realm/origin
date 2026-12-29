package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

var (
	errMaterialWriteReceiptUsage = errors.New("Usage: oh --write-receipt --ledger <volume> --material resident claim|submit|review [options]")
	errResidentReviewDecision    = errors.New("Specify exactly one of --approve and --reject")
)

type materialWriteStatus string

const (
	materialWriteUnknown           materialWriteStatus = "unknown"
	materialWriteNotStarted        materialWriteStatus = "not_started"
	materialWriteReplyFailed       materialWriteStatus = "committed_reply_failed"
	materialWriteCommittedRejected materialWriteStatus = "committed_rejected"
)

func usesMaterialWriteReceipt(args []string) bool {
	return len(args) > 0 && args[0] == "--write-receipt"
}

func misplacedMaterialWriteReceiptOption(flagSet, arg string) bool {
	option, _, _ := strings.Cut(arg, "=")
	if option != "--write-receipt" && option != "-write-receipt" {
		return false
	}
	switch flagSet {
	case "resident claim", "resident submit", "resident review":
		return true
	default:
		return false
	}
}

// Both resident option parsers leave the global flag undefined. Explain its
// placement without enabling receipt mode or replacing the parser error.
func misplacedMaterialWriteReceipt(err error) error {
	return fmt.Errorf("%w; no write was started. Put --write-receipt first after oh and use it only with an explicit --ledger <volume> --material resident claim|submit|review. It changes stderr on failure only; it is not a success receipt", err)
}

func (status *materialWriteStatus) set(next materialWriteStatus) {
	if status != nil {
		*status = next
	}
}

// Only call when the requested mutation is proven accepted by its native
// path, and err is from publishing its usual stdout reply.
func (cmd command) materialReplyError(err error) error {
	if err != nil {
		cmd.writeReceipt.set(materialWriteReplyFailed)
	}
	return err
}

func (status materialWriteStatus) report(w io.Writer) {
	var meaning string
	switch status {
	case materialWriteNotStarted:
		meaning = "The arguments were rejected. No write was started."
	case materialWriteReplyFailed:
		meaning = "The ledger was updated, but the response could not be written. Do not repeat the operation."
	case materialWriteCommittedRejected:
		meaning = "A failing verdict was recorded. Do not repeat the review."
	default:
		status = materialWriteUnknown
		meaning = "The ledger may have been updated. Check it before retrying."
	}
	// This is the only diagnostic in receipt mode. Never reread diagnostics or
	// serialize the original error. An undelivered receipt remains unknown.
	_ = json.NewEncoder(w).Encode(struct {
		Status  materialWriteStatus `json:"status"`
		Meaning string              `json:"meaning"`
	}{Status: status, Meaning: meaning})
}
