package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/origin-realm/origin/cmd/oh/tenant"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const tenantTimeLimit = 2 * time.Minute

type residentOnceOptions struct {
	by          oh.Actor
	model, port string
	original    oh.Ref
	atDigest    string
	afterReturn oh.Ref
}

func registerResidentOnceFlags(f *flag.FlagSet, o *residentOnceOptions) {
	f.StringVar(&o.by.Name, "by", "", "Resident's self-reported name")
	f.StringVar(&o.by.Family, "family", "", "Resident's self-reported model family")
	f.StringVar(&o.model, "model", "", "Model name to request from the running local llama-server")
	f.StringVar(&o.port, "port", "", "Decimal port of the llama-server already running on 127.0.0.1 (does not start a process)")
	f.Func("text-sha256", "Select a task by the lowercase SHA-256 digest of one registered original and submit a single UTF-8 line (at most 512 bytes)", func(value string) error {
		if o.original != "" || !rules.ValidRef(oh.Ref(value)) {
			return errors.New("Provide exactly one 64-character lowercase SHA-256 digest for the original")
		}
		o.original = oh.Ref(value)
		return nil
	})
	f.Func("at-digest", "Use the complete volume-head digest from the initial resident screen to make a new claim only. Requires --text-sha256 and does not resume an existing claim", func(value string) error {
		if o.atDigest != "" || value == "" {
			return errors.New("Provide exactly one nonempty volume-head digest from the initial resident screen")
		}
		o.atDigest = value
		return nil
	})
	f.Func("after-return", "Use the recent return record reference for this task to make a new claim only. Requires --at-digest and --text-sha256", func(value string) error {
		if o.afterReturn != "" || !rules.ValidRef(oh.Ref(value)) {
			return errors.New("Provide exactly one 64-character lowercase return record reference")
		}
		o.afterReturn = oh.Ref(value)
		return nil
	})
}

func (cmd command) residentOnce(ctx context.Context, args []string, diagnostic io.Writer) error {
	if !cmd.materialOnly || strings.TrimSpace(cmd.dir) == "" {
		return errors.New("For a one-shot resident run, explicitly use oh --ledger <dedicated-volume> --material resident once")
	}
	f := flag.NewFlagSet("resident once", flag.ContinueOnError)
	f.SetOutput(diagnostic)
	var o residentOnceOptions
	registerResidentOnceFlags(f, &o)
	if err := validateResidentWriteValues(f, args); err != nil {
		return err
	}
	if err := parse(f, args); err != nil {
		return err
	}
	if o.afterReturn != "" && (o.atDigest == "" || o.original == "") {
		return errors.New("Use --after-return with both --at-digest and --text-sha256")
	}
	if o.atDigest != "" && o.original == "" {
		return errors.New("Use --at-digest with --text-sha256")
	}
	if tenantIdentity(o.by.Name) == "" || tenantIdentity(o.by.Family) == "" || strings.TrimSpace(o.model) == "" {
		return errors.New("Explicitly specify --by, --family, and --model")
	}
	port, err := strconv.ParseUint(o.port, 10, 16)
	if err != nil || port == 0 {
		return errors.New("--port must be a decimal port from 1 to 65535")
	}
	ctx, cancel := context.WithTimeout(ctx, tenantTimeLimit)
	defer cancel()
	client := tenant.Client{Model: o.model, Port: int(port)}
	if err := client.Validate(); err != nil {
		return err
	}
	return cmd.tenantRun(ctx, o.by, client, o.original, o.atDigest, o.afterReturn)
}

func (cmd command) tenantRun(ctx context.Context, by oh.Actor, model tenant.Client, original oh.Ref, atDigest string, afterReturn oh.Ref) error {
	s, err := cmd.tenantSnapshot(ctx)
	if err != nil {
		return err
	}
	if atDigest != "" && s.Digest != atDigest {
		return errors.New("The volume head changed or the digest does not match. Check the initial resident screen again before approving; no new claim will be made automatically")
	}
	release := residentRelease(s)
	if release == nil || release.MaxUSDCents != 0 || !slices.ContainsFunc(release.Families, func(family string) bool {
		return tenantIdentity(family) == tenantIdentity(by.Family)
	}) {
		return errors.New("The volume must have a zero-dollar release authorizing the stated family")
	}
	row, err := tenantSelect(ctx, s, by, model, original, afterReturn)
	if err != nil {
		return err
	}
	if atDigest != "" && row.ClaimRef != "" {
		return errors.New("Approval at a volume head allows a new claim, not resuming an existing one. Check with resident handoff")
	}
	archive, err := resident.Open(cmd.dir)
	if err != nil {
		return err
	}
	detail, err := archive.Detail(ctx, s, row)
	if err != nil {
		return err
	}
	var input tenant.TextInput
	if row.ClaimRef == "" {
		upstream, err := cmd.residentUpstream(ctx, archive, s, row)
		if err != nil {
			return err
		}
		if original != "" {
			links, err := archive.Links(ctx, s, upstream)
			if err != nil {
				return err
			}
			input, err = tenantTextPrompt(ctx, archive, detail, links, original)
			if err != nil {
				return err
			}
		}
		s, row, _, err = cmd.residentClaim(ctx, archive, s, revision{}, detail, upstream, by, model.Model, tenantWrite)
		if err != nil {
			return err
		}
		if atDigest != "" {
			// The approval covers the displayed snapshot and our own single
			// append. Do not refresh to a different head or adopt another claim.
			latest, err := cmd.tenantSnapshot(ctx)
			if err != nil {
				return err
			}
			if latest.Digest != s.Digest {
				return errors.New("The volume head changed after the new claim. No request was sent to the model; check with resident handoff")
			}
			s = latest
		}
		detail, err = archive.Detail(ctx, s, row)
		if err != nil {
			return err
		}
	}
	if err := cmd.tenantPacketCurrent(ctx, archive, s, detail); err != nil {
		return err
	}
	var answer string
	if original != "" {
		if input.Original == "" {
			input, err = tenantTextPrompt(ctx, archive, detail, detail.Upstream, original)
			if err != nil {
				return err
			}
		}
		answer, err = model.AnswerText(ctx, input)
	} else {
		var bodies []string
		bodies, err = tenantUpstreamBodies(ctx, archive, detail.Upstream)
		if err != nil {
			return err
		}
		answer, err = model.Answer(ctx, row.Question.Words, bodies)
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return cmd.tenantSubmit(ctx, archive, row, answer, original)
}

func tenantSelect(ctx context.Context, s oh.Snapshot, by oh.Actor, model tenant.Client, original, afterReturn oh.Ref) (oh.Row, error) {
	rows := s.Rows()
	var pinned oh.Row
	if original != "" {
		var err error
		pinned, err = tenantTextTarget(rows, original)
		if err != nil {
			return oh.Row{}, err
		}
	}
	var held, candidates []oh.Row
	var titles []string
	for _, row := range rows {
		if row.ClaimRef != "" && row.Claim != nil && tenantIdentity(row.Claim.By.Name) == tenantIdentity(by.Name) &&
			tenantIdentity(row.Claim.By.Family) == tenantIdentity(by.Family) {
			held = append(held, row)
		}
		if original == "" && tenantAutoClaimable(s, rows, row) {
			candidates = append(candidates, row)
			titles = append(titles, row.Task)
		}
	}
	if len(held) > 1 {
		return oh.Row{}, errors.New("You have more than one active claim. Use the existing resident commands to handle them explicitly; no claim will be selected or made automatically")
	}
	if len(held) == 1 {
		row := held[0]
		if !tenantEligible(row.Question) || row.Claim.Model != model.Model || (original != "" && pinned.Task != row.Task) {
			return oh.Row{}, errors.New("The active claim does not match the model or original you specified. Check the original claim packet with resident handoff; no new claim will be made")
		}
		return row, nil
	}
	if s.IntakeClosed() {
		return oh.Row{}, errors.New("This volume no longer issues new claim tickets")
	}
	if afterReturn != "" {
		if len(pinned.Question.Needs) != 0 {
			return oh.Row{}, errors.New("A return record can be used for a new claim only on an ordinary material task with no upstream tasks")
		}
		if returned, ok := resident.ReturnedClaim(s, pinned, by); !ok || returned != afterReturn {
			return oh.Row{}, errors.New("No current record shows that you returned this task without submitting. Check with resident handoff; no new claim will be made")
		}
		return pinned, nil
	}
	if original != "" {
		if !tenantAutoClaimable(s, rows, pinned) {
			return oh.Row{}, errors.New("The task for this original cannot be claimed automatically now. Check with resident handoff and make a new claim manually after a rejection or return")
		}
		return pinned, nil
	}
	if len(candidates) == 0 {
		return oh.Row{}, errors.New("No material task is available to claim automatically. Check with resident handoff and make a new claim manually after a rejection or return")
	}
	index, err := model.Choose(ctx, titles)
	if err != nil {
		return oh.Row{}, err
	}
	if err := ctx.Err(); err != nil {
		return oh.Row{}, err
	}
	if index < 0 || index >= len(candidates) {
		return oh.Row{}, errors.New("The model did not select a valid task index")
	}
	return candidates[index], nil
}

func tenantTextTarget(rows []oh.Row, original oh.Ref) (oh.Row, error) {
	var match oh.Row
	for _, row := range rows {
		if tenantEligible(row.Question) && row.Question.Material == original {
			if match.Task != "" {
				return oh.Row{}, errors.New("This original's SHA-256 digest matches more than one ordinary material task. Check with resident handoff; no claim will be made or resumed automatically")
			}
			match = row
		}
	}
	if match.Task == "" {
		return oh.Row{}, errors.New("No matching ordinary material original was found in this volume. Check the SHA-256 digest reported by resident extract --kind original")
	}
	return match, nil
}

// Match the world ledger's identity normalization, with name and family both required.
func tenantIdentity(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func tenantEligible(q oh.Question) bool {
	return q.Material != "" && resident.IsQuestion(q) && q.MaterialChecker == ""
}

func tenantAutoClaimable(s oh.Snapshot, rows []oh.Row, row oh.Row) bool {
	if row.ClaimRef != "" || row.Status != oh.NotSubmitted || !tenantEligible(row.Question) || !tenantNeedsReady(rows, row.Question.Needs) {
		return false
	}
	// A previous filing or explicit return requires a human to take the
	// next claim, even if a subsequent state projection looks unsubmitted.
	return !slices.ContainsFunc(s.Log, func(record oh.Record) bool {
		return record.Rejection == "" && record.Entry.Task == row.Task &&
			(record.Entry.Submission != nil || record.Entry.Waste != nil)
	})
}

func tenantNeedsReady(rows []oh.Row, needs []string) bool {
	for _, need := range needs {
		if !slices.ContainsFunc(rows, func(row oh.Row) bool {
			return row.Task == need && row.Status == oh.Passed && row.Submission != nil && tenantEligible(row.Question)
		}) {
			return false
		}
	}
	return true
}

func (cmd command) tenantSnapshot(ctx context.Context) (oh.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return oh.Snapshot{}, err
	}
	s, _, err := cmd.stageScoped(ctx, true, true, "")
	if err != nil {
		return s, err
	}
	if why := s.HistoricalRefusal(); why != "" {
		return s, fmt.Errorf("Cannot hand off this volume: %s", why)
	}
	_, err = resident.Check(ctx, cmd.dir, s)
	return s, err
}

func tenantTextPrompt(ctx context.Context, archive resident.Archive, detail resident.Detail, links []resident.UpstreamLink, original oh.Ref) (tenant.TextInput, error) {
	// Archive.Detail reads and verifies these exact archive bytes. Bind the
	// very same contents to the operator's selected digest and model input.
	if detail.OriginalRef != original || oh.BytesDigest([]byte(detail.Original)) != original {
		return tenant.TextInput{}, errors.New("The original does not match the stated SHA-256 digest; no material was sent or replaced")
	}
	bodies, err := tenantUpstreamBodies(ctx, archive, links)
	if err != nil {
		return tenant.TextInput{}, err
	}
	input := tenant.TextInput{Question: detail.Task.Question.Words, Original: detail.Original, Upstreams: bodies}
	return input, tenant.ValidateTextInput(input)
}

func tenantUpstreamBodies(ctx context.Context, archive resident.Archive, links []resident.UpstreamLink) ([]string, error) {
	bodies := make([]string, 0, len(links))
	for _, link := range links {
		body, err := archive.Raw(ctx, link.Body)
		if err != nil {
			return nil, err
		}
		bodies = append(bodies, string(body))
	}
	return bodies, nil
}

func (cmd command) tenantPacketCurrent(ctx context.Context, archive resident.Archive, s oh.Snapshot, detail resident.Detail) error {
	if detail.Packet == nil || detail.Task.Claim == nil || detail.Task.ClaimRef == "" ||
		detail.Packet.Commit != "" || detail.Packet.Tree != "" {
		return errors.New("There is no current material claim packet")
	}
	// Manual claims do not pass through the model's menu filter. Enforce the
	// same boundary on every active packet before sending or using its answer.
	if !tenantNeedsReady(s.Rows(), detail.Task.Question.Needs) {
		return errors.New("A one-shot resident run accepts only passed ordinary material tasks as upstream. The current claim ticket is unchanged")
	}
	upstream, err := cmd.residentUpstream(ctx, archive, s, detail.Task)
	if err != nil {
		return err
	}
	if !slices.Equal(upstream, detail.Packet.Upstream) || len(detail.Upstream) != len(upstream) {
		return errors.New("The upstream material changed; neither the original claim ticket nor the upstream material will be replaced")
	}
	for i, link := range detail.Upstream {
		if link.Use != upstream[i] || link.Body == "" {
			return errors.New("No reviewed upstream submission body is available to read with current permission")
		}
	}
	return nil
}

func (cmd command) tenantSubmit(ctx context.Context, archive resident.Archive, claimed oh.Row, answer string, original oh.Ref) error {
	if original != "" {
		if err := tenant.ValidateTextAnswer(answer); err != nil {
			return err
		}
	} else {
		if strings.TrimSpace(answer) == "" || len(answer) > 64 {
			return errors.New("The model must submit nonempty printable ASCII, at most 64 bytes")
		}
		for i := range len(answer) {
			if answer[i] < 0x20 || answer[i] > 0x7e {
				return errors.New("The model must submit printable ASCII")
			}
		}
	}
	// Unrelated work may have landed during inference. Reopen, but never
	// replace the claim token captured before inference with a new token.
	s, err := cmd.tenantSnapshot(ctx)
	if err != nil {
		return err
	}
	if original != "" {
		matched, err := tenantTextTarget(s.Rows(), original)
		if err != nil {
			return err
		}
		if matched.Task != claimed.Task {
			return errors.New("The original no longer matches the claim; nothing was submitted")
		}
	}
	row, err := lookup(s, claimed.Task)
	if err != nil {
		return err
	}
	if row.ClaimRef != claimed.ClaimRef || row.Claim == nil || *row.Claim != *claimed.Claim {
		return errors.New("The current claim ticket changed; the old reply will not be submitted against a new claim ticket")
	}
	detail, err := archive.Detail(ctx, s, row)
	if err != nil {
		return err
	}
	if err := cmd.tenantPacketCurrent(ctx, archive, s, detail); err != nil {
		return err
	}
	return cmd.fileResidentSubmission(ctx, archive, s, revision{}, detail, detail.Packet.Upstream, claimed.Claim.By, []byte(answer), tenantWrite)
}
