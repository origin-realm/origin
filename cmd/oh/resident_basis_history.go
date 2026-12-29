package main

import (
	"context"
	"errors"
	"flag"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

var errResidentBasisHistoryUsage = errors.New("Only if authorized to read this entire standalone local ordinary material volume, use oh --ledger <original-volume> --material resident handoff --id <task> --basis-history=<full-passed-submission>. Do not combine with other handoff options")
var errResidentBasisHistoryBook = errors.New("Could not verify the standalone local ordinary material volume, or it changed during the query; no basis history returned")

type residentBasisHistoryView struct {
	resident.BasisHistory
	Coverage string `json:"coverage"`
	Meaning  string `json:"meaning"`
}

func registerResidentBasisHistory(f *flag.FlagSet, ticket **string) {
	f.Func("basis-history", "Read verified formal adoption history for an exact passed submission. Use only with --id and only if authorized to read the entire standalone local ordinary material volume", func(value string) error {
		if *ticket != nil {
			return errResidentBasisHistoryUsage
		}
		*ticket = &value
		return nil
	})
}

func (cmd command) residentBasisHistory(ctx context.Context, f *flag.FlagSet, args []string, task string, ticket oh.Ref) error {
	if f.NFlag() != 2 || validateResidentPickFlags(f, args) != nil ||
		strings.TrimSpace(task) == "" || !rules.ValidRef(ticket) {
		return errResidentBasisHistoryUsage
	}
	return cmd.readOrdinaryResidentBook(ctx, errResidentBasisHistoryUsage, errResidentBasisHistoryBook, func(book command, s oh.Snapshot) (any, error) {
		archive, err := resident.Open(book.dir)
		if err != nil {
			return nil, errResidentBasisHistoryBook
		}
		history, err := archive.BasisHistory(ctx, s, task, ticket)
		if err != nil {
			return nil, err
		}
		return residentBasisHistoryView{
			BasisHistory: history,
			Coverage:     "verified-only",
			Meaning:      "Shows formal adoptions verified in this snapshot for the exact passed ticket's family. A keep retains the same body bytes; branches are not collapsed by matching bytes or ranked. The query refuses if it cannot verify material needed to check possible adoptions. This describes only this snapshot. This does not replace a ticket, change a claim or verdict, or grant access. Replay arguments are read-only and for this same volume only. Replay still checks the entire volume and can fail if unrelated material is missing.",
		}, nil
	})
}
