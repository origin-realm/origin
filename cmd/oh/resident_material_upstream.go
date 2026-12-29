package main

import (
	"context"
	"errors"
	"flag"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const residentUpstreamCheckLength = 12
const residentUpstreamArgvMeaning = "When takeBodyArgv is present, invoke the pinned local program for the same explicitly selected volume. Pass each array item as a separate argument and add --out <new-absolute-path-outside-volume>. Do not execute display text."

var (
	errResidentUpstreamUsage  = errors.New("Use only in an explicitly selected standalone local materials volume: resident extract --prerequisite <short-selector> --out <new-absolute-path-outside-volume>. Do not combine with other selectors")
	errResidentUpstreamTarget = errors.New("The short selector is invalid or no longer identifies the upstream ticket from this volume bound to the original claim. Reopen the handoff with the same seat; do not substitute a different ticket")
	errResidentUpstreamOutput = errors.New("Nothing saved. --out must be an absolute path to a new file in a local directory outside the volume")
)

type residentUpstreamReply struct {
	resident.UpstreamLink
	TakeBodyArgv []string `json:"takeBodyArgv,omitempty"`
}

type residentUpstreamSelection struct {
	step, position int
	check          string
}

type residentClaimRead struct {
	resident.Detail
	residentDraftRead
	BodyGuide      string                 `json:"bodyGuide"`
	RetryGuide     *residentRetryGuide    `json:"retryGuide,omitempty"`
	SubmitGuide    *residentSubmitGuide   `json:"submitGuide,omitempty"`
	ReturnCommand  string                 `json:"returnCommand,omitempty"`
	PreviousReturn *residentReturnHandoff `json:"previousReturn,omitempty"`
}

func residentUpstreamReplyLinks(links []resident.UpstreamLink) []residentUpstreamReply {
	out := make([]residentUpstreamReply, len(links))
	for i, link := range links {
		out[i].UpstreamLink = link
	}
	return out
}

func prepareResidentUpstreamTake(f *flag.FlagSet, args []string, target, out string) (*residentUpstreamSelection, error) {
	requested := false
	f.Visit(func(option *flag.Flag) {
		requested = requested || option.Name == "prerequisite"
	})
	if !requested {
		return nil, nil
	}
	if f.NFlag() != 2 || !filepath.IsAbs(out) || validateResidentPickFlags(f, args) != nil {
		return nil, errResidentUpstreamUsage
	}
	stepText, rest, found := strings.Cut(target, ":")
	positionText, check, complete := strings.Cut(rest, ":")
	step, stepErr := strconv.Atoi(stepText)
	position, positionErr := strconv.Atoi(positionText)
	if !found || !complete || stepErr != nil || positionErr != nil || step < 1 || position < 1 ||
		strconv.Itoa(step) != stepText || strconv.Itoa(position) != positionText ||
		len(check) != residentUpstreamCheckLength || strings.Trim(check, "0123456789abcdef") != "" {
		return nil, errResidentUpstreamTarget
	}
	return &residentUpstreamSelection{step: step, position: position, check: check}, nil
}

func (cmd command) residentUpstreamVolume(s oh.Snapshot) oh.Ref {
	if !cmd.liveVerdictScope(s) {
		return ""
	}
	root, err := filepath.EvalSymlinks(cmd.dir)
	if err != nil {
		return ""
	}
	// Like the existing quotation locator, a copy in another volume cannot
	// use a selector issued for this local root.
	return residentReferenceVolume(root)
}

func residentActiveClaimAt(s oh.Snapshot, step int) (oh.Row, bool) {
	if step < 1 || step > len(s.Log) {
		return oh.Row{}, false
	}
	record := s.Log[step-1]
	if record.Step != step || record.Rejection != "" || record.Entry.Claim == nil {
		return oh.Row{}, false
	}
	row, ok := s.RowAt(len(s.Log), record.Entry.Task)
	if !ok || row.Question.Material == "" || !resident.OnlyMaterial(row.Question) || row.Claim == nil ||
		*row.Claim != *record.Entry.Claim || row.ClaimRef != rules.Ticket(step, record.Ref) {
		return oh.Row{}, false
	}
	return row, true
}

func residentUpstreamBound(s oh.Snapshot, claimStep int, consumer oh.Row, link resident.UpstreamLink) bool {
	if link.Parent != nil || !rules.ValidRef(link.Submission) || !rules.ValidRef(link.CheckInput) ||
		!rules.ValidRef(link.Body) || !slices.Contains(consumer.Question.Needs, link.Task) {
		return false
	}
	// A packet's exact use must have been available when claimed and still
	// belong to the same passed filing. Equal body/manifest bytes are not a
	// substitute for the ticket in either cut.
	for _, step := range []int{claimStep - 1, len(s.Log)} {
		row, ok := s.RowAt(step, link.Task)
		if !ok || row.Status != oh.Passed || row.Question.Material == "" || !resident.OnlyMaterial(row.Question) ||
			row.Ticket != link.Submission || row.Submission == nil ||
			row.Submission.CheckInput != link.CheckInput || row.Submission.Tree != link.Tree {
			return false
		}
	}
	return true
}

func residentUpstreamCheck(volume oh.Ref, s oh.Snapshot, step, position int, row oh.Row, link resident.UpstreamLink) string {
	ref := oh.Digest(struct {
		Format        string
		Volume        oh.Ref
		Prefix        string
		Claim, Packet oh.Ref
		Position      int
		Use           oh.Use
		Body          oh.Ref
	}{Format: "oh-upstream-pick/v1", Volume: volume, Prefix: s.PrefixDigest(step), Claim: row.ClaimRef,
		Packet: row.Claim.Packet, Position: position, Use: link.Use, Body: link.Body})
	return string(ref)[:residentUpstreamCheckLength]
}

// Decorate only an already checked read reply. The archived packet has no
// command, output path or new wire field.
func (cmd command) addResidentUpstreamArgv(s oh.Snapshot, row oh.Row, links []residentUpstreamReply) bool {
	if row.Claim == nil || len(links) == 0 {
		return false
	}
	volume := cmd.residentUpstreamVolume(s)
	if volume == "" {
		return false
	}
	for i := len(s.Log) - 1; i >= 0; i-- {
		record := s.Log[i]
		if record.Rejection != "" || record.Entry.Task != row.Task || record.Entry.Claim == nil {
			continue
		}
		active, ok := residentActiveClaimAt(s, i+1)
		if !ok || active.ClaimRef != row.ClaimRef || s.PrefixDigest(record.Step) == "" {
			return false
		}
		added := false
		for j := range links {
			link := &links[j]
			if !residentUpstreamBound(s, record.Step, active, link.UpstreamLink) {
				continue
			}
			check := residentUpstreamCheck(volume, s, record.Step, j+1, active, link.UpstreamLink)
			target := strconv.Itoa(record.Step) + ":" + strconv.Itoa(j+1) + ":" + check
			link.TakeBodyArgv = []string{"resident", "extract", "--prerequisite", target}
			added = true
		}
		return added
	}
	return false
}

func (cmd command) writeResidentClaimRead(s oh.Snapshot, read residentClaimRead) error {
	links := residentUpstreamReplyLinks(read.Upstream)
	if !cmd.addResidentUpstreamArgv(s, read.Task, links) {
		return cmd.write(read)
	}
	return cmd.write(struct {
		residentClaimRead
		Upstream []residentUpstreamReply `json:"upstreamMaterials"`
	}{residentClaimRead: read, Upstream: links})
}

func (cmd command) writeResidentUpstreamHandoff(s oh.Snapshot, read residentHandoffRead) error {
	links := residentUpstreamReplyLinks(read.Upstream)
	if !cmd.addResidentUpstreamArgv(s, read.Task, links) {
		return cmd.write(read)
	}
	return cmd.write(struct {
		residentHandoffRead
		Upstream []residentUpstreamReply `json:"upstreamMaterials"`
	}{residentHandoffRead: read, Upstream: links})
}

func (cmd command) residentTakeUpstream(ctx context.Context, s oh.Snapshot, selected residentUpstreamSelection, out string) error {
	volume := cmd.residentUpstreamVolume(s)
	row, ok := residentActiveClaimAt(s, selected.step)
	if volume == "" || !ok || s.PrefixDigest(selected.step) == "" {
		return errResidentUpstreamTarget
	}
	destination, err := residentOutputOutside(out, cmd.dir)
	if err != nil || !residentScopeLocalPath(destination) || !filepath.IsLocal(filepath.Base(destination)) ||
		residentScopeFileInfo(filepath.Dir(destination), true) == nil {
		return errResidentUpstreamOutput
	}
	archive, err := resident.Open(cmd.dir)
	if err != nil {
		return errResidentUpstreamTarget
	}
	detail, err := archive.Detail(ctx, s, row)
	if err != nil || detail.Packet == nil || selected.position < 1 || selected.position > len(detail.Packet.Upstream) ||
		len(detail.Packet.Upstream) != len(detail.Upstream) {
		return errResidentUpstreamTarget
	}
	link := detail.Upstream[selected.position-1]
	if link.Use != detail.Packet.Upstream[selected.position-1] || !residentUpstreamBound(s, selected.step, row, link) ||
		selected.check != residentUpstreamCheck(volume, s, selected.step, selected.position, row, link) {
		return errResidentUpstreamTarget
	}
	raw, err := archive.Raw(ctx, link.Body)
	if err != nil {
		return errResidentUpstreamTarget
	}
	if ctx.Err() != nil || !cmd.residentHeadUnchanged(s) {
		return errResidentUpstreamTarget
	}
	if err := saveResidentBytes(destination, raw); err != nil {
		return errResidentUpstreamOutput
	}
	return cmd.write(struct {
		ClaimStep  int    `json:"claimStep"`
		Position   int    `json:"position"`
		Task       string `json:"task"`
		Submission oh.Ref `json:"submission"`
		CheckInput oh.Ref `json:"checkInput"`
		SHA256     oh.Ref `json:"sha256"`
		Bytes      int    `json:"bytes"`
		Meaning    string `json:"meaning"`
	}{ClaimStep: selected.step, Position: selected.position, Task: link.Task, Submission: link.Submission,
		CheckInput: link.CheckInput, SHA256: link.Body, Bytes: len(raw),
		Meaning: "Saved the body of the upstream ticket in this volume bound to the original claim. The short selector prevents accidental selection; it does not grant permission, reverify the result, or write to the ledger."})
}
