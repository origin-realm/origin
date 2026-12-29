package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
	"github.com/origin-realm/origin/worldpack/timeline"
)

var errReadTicketPair = errors.New("Could not verify the ticket-pair bundle. No links or materials displayed.")

type readTicketPair struct {
	index ticketPairIndex
	root  os.FileInfo
	files [2][3][]byte
}

func readTicketPairBundles(ctx context.Context, args []string, output io.Writer) error {
	if len(args) != 2 && (len(args) != 4 || args[2] != "--upstream-bundle") {
		return errReadTicketPair
	}
	roots := []string{args[0]}
	if len(args) == 4 {
		roots = append(roots, args[3])
	}
	for i, root := range roots {
		roots[i] = filepath.FromSlash(root)
		if !residentScopeLocalPath(roots[i]) || filepath.Clean(roots[i]) != roots[i] {
			return errReadTicketPair
		}
	}
	type shownTicket struct {
		Submission     oh.Ref            `json:"submission"`
		SubmissionStep int               `json:"submissionStep"`
		ReviewStep     int               `json:"reviewStep"`
		ReviewRef      oh.Ref            `json:"reviewRef"`
		Materials      replayedMaterials `json:"materials"`
	}
	ticket := func(a ticketPairAnchor) shownTicket {
		return shownTicket{a.Submission, a.SubmissionStep, a.Review.Step, a.Review.Ref, a.Materials}
	}
	type shownPair struct {
		Digest   string      `json:"digest"`
		Steps    int         `json:"steps"`
		Selected shownTicket `json:"selected"`
		Upstream shownTicket `json:"upstream"`
	}
	var first readTicketPair
	pairs := make([]shownPair, 0, len(roots))
	meaning := ""
	for _, root := range roots {
		if ctx.Err() != nil {
			return errReadTicketPair
		}
		p, err := loadTicketPair(root)
		if err != nil {
			return errReadTicketPair
		}
		if len(pairs) == 0 {
			first = p
		} else {
			if os.SameFile(first.root, p.root) || first.index.Upstream != p.index.Selected ||
				first.index.Selected.Submission == p.index.Upstream.Submission {
				return errReadTicketPair
			}
			for i, raw := range first.files[1] {
				if !bytes.Equal(raw, p.files[0][i]) {
					return errReadTicketPair
				}
			}
		}
		x, y := p.index.Selected, p.index.Upstream
		meaning += fmt.Sprintf("The selected ticket was submitted at step %d. The bundle states that it directly bound the upstream ticket submitted at step %d. ", x.SubmissionStep, y.SubmissionStep)
		pairs = append(pairs, shownPair{p.index.Digest, p.index.Steps, ticket(x), ticket(y)})
	}
	if len(pairs) == 2 {
		meaning += "The two bundles agree on the shared ticket anchor and the exact bytes of all three of its files. "
	}
	meaning += "This checks only the internal consistency of bundle materials and declarations. Not supplying a second bundle does not show that no earlier or other bindings were registered. Check the source volume for ledger bindings, original verdicts, external verification output, and current eligibility. No permission is granted. " + registeredMaterialUseMeaning
	if ctx.Err() != nil {
		return errReadTicketPair
	}
	if err := (command{stdout: output}).write(struct {
		Meaning string      `json:"meaning"`
		Pairs   []shownPair `json:"pairs"`
	}{meaning, pairs}); err != nil {
		return errReadTicketPair
	}
	return nil
}

func loadTicketPair(root string) (readTicketPair, error) {
	var p readTicketPair
	rootInfo, err := exactTicketPairDirectory(root, "ticket-pair.json", "selected", "upstream")
	if err != nil {
		return p, err
	}
	p.root = rootInfo
	raw, err := readTicketPairFile(root, "ticket-pair.json")
	if err != nil || json.Unmarshal(raw, &p.index) != nil {
		return p, errReadTicketPair
	}
	canonical, err := p.index.encode()
	x, y := p.index.Selected, p.index.Upstream
	if err != nil || !bytes.Equal(raw, canonical) || p.index.Meaning != ticketPairMeaning ||
		!residentScopeAnchor.MatchString(p.index.Digest) ||
		!validPairAnchor(x, p.index.Steps) || !validPairAnchor(y, p.index.Steps) ||
		!validPairRecords(x, y) {
		return p, errReadTicketPair
	}
	for i, part := range []struct {
		dir    string
		anchor ticketPairAnchor
	}{{"selected", x}, {"upstream", y}} {
		a := part.anchor
		dir := filepath.Join(root, part.dir)
		if _, err := exactTicketPairDirectory(dir, "original.bin", "body.bin", "receipt.bin"); err != nil {
			return p, err
		}
		for j, file := range []struct {
			name string
			ref  oh.Ref
		}{{"original.bin", a.Materials.Original}, {"body.bin", a.Materials.Body}, {"receipt.bin", a.Materials.Receipt}} {
			data, err := readTicketPairFile(dir, file.name)
			if err != nil || rules.BytesDigest(data) != file.ref {
				return p, errReadTicketPair
			}
			p.files[i][j] = data
		}
		if len(bytes.TrimSpace(p.files[i][1])) == 0 {
			return p, errReadTicketPair
		}
		rawReceipt := p.files[i][2]
		var r resident.Receipt
		if json.Unmarshal(rawReceipt, &r) != nil || r.Task != a.Task || r.Submission != a.Submission ||
			r.Exit != 0 || !r.Approved || !rules.ValidRef(r.Input) || !rules.ValidRef(r.Stdout) {
			return p, errReadTicketPair
		}
		sameReceipt, err := json.Marshal(r)
		if err != nil || !bytes.Equal(rawReceipt, sameReceipt) {
			return p, errReadTicketPair
		}
		if i == 1 && p.index.Use != (oh.Use{Task: r.Task, Submission: r.Submission, Tree: r.Tree, CheckInput: r.Input}) {
			return p, errReadTicketPair
		}
	}
	return p, nil
}

func validPairAnchor(a ticketPairAnchor, steps int) bool {
	return a.Task != "" && a.QuestionStep > 0 && a.QuestionStep < a.SubmissionStep &&
		a.SubmissionStep < a.Review.Step && a.Review.Step <= steps &&
		a.Review.Approved && a.Review.Status == oh.Passed && rules.ValidRef(a.Review.Ref) &&
		rules.ValidRef(a.QuestionRef) && rules.ValidRef(a.SubmissionRecordRef) &&
		a.Submission == rules.SubmissionTicket(a.SubmissionStep, a.QuestionRef, a.SubmissionRecordRef)
}

func validPairRecords(x, y ticketPairAnchor) bool {
	// Each anchor is already strictly ordered. With Y's review before X
	// submits, only X's opening step can collide with any of Y's steps.
	return x.Task != y.Task && x.Submission != y.Submission && y.Review.Step < x.SubmissionStep &&
		x.QuestionStep != y.QuestionStep && x.QuestionStep != y.SubmissionStep && x.QuestionStep != y.Review.Step
}

func exactTicketPairDirectory(dir string, names ...string) (os.FileInfo, error) {
	if err := timeline.CheckPortableDirectory(dir); err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	named, statErr := os.Lstat(dir)
	if err != nil || statErr != nil || !named.IsDir() || !os.SameFile(info, named) {
		return nil, errReadTicketPair
	}
	entries, err := f.ReadDir(len(names) + 1)
	if err != nil || len(entries) != len(names) {
		return nil, errReadTicketPair
	}
	for _, entry := range entries {
		if !slices.Contains(names, entry.Name()) {
			return nil, errReadTicketPair
		}
	}
	return info, nil
}

func readTicketPairFile(dir, name string) ([]byte, error) {
	f, err := timeline.OpenPortableFile(dir, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := resident.ReadBytes(f)
	if err != nil {
		return nil, err
	}
	return raw, timeline.RecheckPortableFile(f)
}
