package entry

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/origin-realm/origin/worldpack/oh"
)

var (
	lowerHex     = regexp.MustCompile(`^[0-9a-f]+$`)
	privateProse = regexp.MustCompile(`(?i)(?:[\\/=` + "`" + `]|%[a-f0-9]{2}|%[a-z_][a-z0-9_]*%|(?:^|[\s("'“‘])--?[\p{L}\p{N}]|\$[({]|(?:^|\s)(?:\|\|?|&&|[<>]{1,2}|-)\s|\b(?:passphrases?|access[-_ ]?keys?|passwords?|secret[-_ ]?keys?)\b|\b(?:sk-|gh[pousr]_|github_pat_|eyJ[A-Za-z0-9_-]+\.))`)
	// Only ASCII letters and digits extend a credential word. Han characters
	// and identifier separators such as underscores delimit it.
	credentialProse = regexp.MustCompile(`(?:^|[^A-Za-z0-9])(?i:auth|bearer|passwords?|passwd|secrets?|tokens?|credentials?|authorization|api[-_ ]?keys?)(?:$|[^A-Za-z0-9])`)
	commandProse    = regexp.MustCompile(`(?i)\b(?:[\w.-]+\.(?:exe|cmd|bat|ps1|sh)|cmd|powershell|pwsh|sh|bash|curl|wget|python3?|git\s+(?:diff|show|log|status|rev-parse)|go\s+(?:test|run|build|tool|env))\s+\S`)
	commandShape    = regexp.MustCompile(`(?im)\b(?:[a-z0-9_.-]+[-_](?:cli|ctl|tool)\s+\S|[a-z0-9_.-]+\s+(?:authenticate|authorize|login|logon|exec|eval|invoke|setenv|configure)\s+\S)|^\s*[a-z0-9_.]+[-_][a-z0-9_.-]+\s+[a-z0-9_.-]+\s+\S`)
	relativeScope   = regexp.MustCompile(`^[\p{L}\p{N}_.-]+(?:/[\p{L}\p{N}_.-]+)*$`)
	privateScope    = regexp.MustCompile(`(?i)(?:^|[./_-])(?:auth|creds?|credentials?|secrets?|passwords?|token|api[-_]?key|fuben|env)(?:$|[./_-])`)
)

func residenceRef(text string) bool { return len(text) == 64 && lowerHex.MatchString(text) }

func displayRef(ref oh.Ref) oh.Ref {
	if residenceRef(string(ref)) {
		return ref
	}
	return ""
}

func displayGit(text string) string {
	if (len(text) == 40 || len(text) == 64) && lowerHex.MatchString(text) {
		return text
	}
	return ""
}

// The browser sees a purpose-built projection, never the serialized material.
// Hide an entire suspect prose value instead of trying to redact substrings
// of an absolute path, command or credential. Real material stays local.
func residenceText(text string) string {
	if len(text) > 4096 || privateProse.MatchString(text) || credentialProse.MatchString(text) || commandProse.MatchString(text) || commandShape.MatchString(text) {
		return ""
	}
	for _, r := range text {
		if unicode.Is(unicode.Cf, r) || unicode.IsControl(r) && r != '\n' {
			return ""
		}
	}
	return text
}

func residenceName(name string) string {
	if len(name) > 160 || strings.ContainsRune(name, '\n') {
		return ""
	}
	return residenceText(name)
}

// Untrusted browser prose is limited to printable ASCII, line feeds and
// common English typography. The original material is never changed.
func residenceEnglish(text string) bool {
	return !strings.ContainsFunc(text, func(r rune) bool {
		switch r {
		case '\n', '‘', '’', '“', '”', '–', '—', '…':
			return false
		default:
			return r < ' ' || r > '~'
		}
	})
}

// Keep only complete safe English sentences before the first suspect
// sentence. Never salvage any fragment when the character check fails.
func residenceProse(text string) (string, bool) {
	if len(text) > 4096 || !residenceEnglish(text) {
		return "", text != ""
	}
	if safe := residenceText(text); safe != "" || text == "" {
		return safe, false
	}
	start := 0
	for i, r := range text {
		if !strings.ContainsRune(".!?…", r) {
			continue
		}
		end := i + len(string(r))
		if end < len(text) && !strings.ContainsRune(" \n", rune(text[end])) {
			continue
		}
		if residenceText(text[start:end]) == "" {
			break
		}
		start = end
	}
	return strings.TrimSpace(text[:start]), true
}

func displayResidenceAlias(value, prefix string) string {
	suffix, reserved := strings.CutPrefix(value, prefix)
	if value != "" && (!residenceEnglish(value) || residenceName(value) == "" || reserved && residenceRef(suffix)) {
		return prefix + string(oh.BytesDigest([]byte(value)))
	}
	return value
}

func residenceTask(task string) string {
	return displayResidenceAlias(task, "task-")
}

func displayResidenceName(name string) string {
	return displayResidenceAlias(name, "name-")
}

func residenceActor(actor oh.Actor) oh.Actor {
	return oh.Actor{Name: displayResidenceName(actor.Name), Family: displayResidenceName(actor.Family)}
}

func residenceQuestion(q *oh.Question, local bool) Row {
	scope := make([]string, 0, len(q.Scope))
	for _, part := range q.Scope {
		if len(part) <= 260 && residenceEnglish(part) && relativeScope.MatchString(part) && !strings.Contains(part, "..") && !privateScope.MatchString(part) {
			scope = append(scope, part)
		}
	}
	needs := make([]string, 0, len(q.Needs))
	for _, task := range q.Needs {
		needs = append(needs, residenceTask(task))
	}
	var kind oh.Kind
	switch q.Kind {
	case oh.Fix, oh.Feature, oh.Refactor, oh.Research:
		kind = q.Kind
	}
	var words string
	var redacted bool
	if q.MaterialChecker != "" || q.Material != "" && !local {
		// Explicitly filed private questions stay private even when the
		// operator mounts their ledger as a read-only reference volume.
		redacted = true
	} else {
		words, redacted = residenceProse(q.Words)
	}
	return Row{"words": words, "wordsRedacted": redacted, "kind": kind, "base": displayGit(q.Base),
		"scope": scope, "needs": needs, "redExit": q.RedExit}
}

func residenceSubmission(s *oh.Submission) Row {
	return Row{"commit": displayGit(s.Commit), "tree": displayGit(s.Tree), "by": residenceActor(s.By),
		"scope": displayRef(s.Scope), "claim": displayRef(s.Claim)}
}

func residenceClaim(c *oh.Claim) Row {
	return Row{"by": residenceActor(c.By), "model": displayResidenceName(c.Model), "packet": displayRef(c.Packet)}
}

func residenceReceipt(r *oh.Receipt) Row {
	subject := make([]Row, 0, 1)
	if len(r.Subject) == 1 {
		digests := r.Subject[0].Digest
		subject = append(subject, Row{"digest": Row{"gitCommit": displayGit(digests["gitCommit"]), "gitTree": displayGit(digests["gitTree"])}})
	}
	result := r.Predicate.Result
	if result != "PASSED" && result != "FAILED" {
		result = ""
	}
	return Row{"subject": subject, "predicate": Row{"result": result, "ohExitCode": r.Predicate.ExitCode,
		"ohOutputSha256": displayRef(r.Predicate.Output)}}
}

func residenceEntry(e oh.Entry, local, native bool) (kind string, display Row) {
	display = Row{"task": residenceTask(e.Task)}
	switch {
	case e.Question != nil:
		display["question"] = residenceQuestion(e.Question, local)
		return "question", display
	case e.Submission != nil:
		display["submission"] = residenceSubmission(e.Submission)
		return "submission", display
	case e.Verification != nil:
		v := e.Verification
		reason, redacted := residenceReviewProse(v.Reason, native)
		review := Row{"submission": displayRef(v.Submission), "commit": displayGit(v.Commit), "tree": displayGit(v.Tree),
			"by": residenceActor(v.By), "decidedBy": displayResidenceName(v.DecidedBy), "approved": v.Approved,
			"reason": reason, "reasonRedacted": redacted, "beforeRed": v.BeforeRed}
		if v.Before != nil && !native {
			review["before"] = residenceReceipt(v.Before)
		}
		if v.After != nil && !native {
			review["after"] = residenceReceipt(v.After)
		}
		if v.Proof != nil && !native {
			review["proof"] = Row{"result": displayRef(v.Proof.Result)}
		}
		display["verification"] = review
		return "verification", display
	case e.Waste != nil:
		w := e.Waste
		reason, redacted := residenceReviewProse(w.Reason, native)
		display["waste"] = Row{"submission": displayRef(w.Submission), "claim": displayRef(w.Claim), "at": displayGit(w.At),
			"scope": displayRef(w.Scope), "by": residenceActor(w.By), "reason": reason, "reasonRedacted": redacted}
		return "waste", display
	case e.Claim != nil:
		display["claim"] = residenceClaim(e.Claim)
		return "claim", display
	case e.Release != nil:
		r := e.Release
		families := make([]string, 0, len(r.Families))
		for _, family := range r.Families {
			if name := displayResidenceName(family); name != "" {
				families = append(families, name)
			}
		}
		display["release"] = Row{"households": r.Households, "families": families, "maxUsdCents": r.MaxUSDCents,
			"decidedBy": displayResidenceName(r.DecidedBy)}
		return "release", display
	}
	return "", display
}

func residenceRows(rows []oh.Row, local bool) []Row {
	result := make([]Row, 0, len(rows))
	for _, row := range rows {
		display := residenceJudgment(row)
		display["task"] = residenceTask(row.Task)
		display["question"] = residenceQuestion(&row.Question, local)
		if row.Submission != nil {
			display["submission"] = residenceSubmission(row.Submission)
		}
		if row.Claim != nil {
			display["claim"] = residenceClaim(row.Claim)
		}
		result = append(result, display)
	}
	return result
}

func residenceJudgment(row oh.Row) Row {
	because, redacted := residenceReviewProse(row.Because, row.Question.MaterialChecker != "")
	return Row{"status": row.Status, "submissionRef": displayRef(row.Ticket), "claimRef": displayRef(row.ClaimRef),
		"because": because, "becauseRedacted": redacted, "decidedBy": displayResidenceName(row.DecidedBy),
		"reviewer": residenceActor(row.Reviewer), "beforeRed": row.BeforeRed, "observedAt": displayGit(row.ObservedAt)}
}

func residenceReviewProse(text string, native bool) (string, bool) {
	if native {
		return "", text != ""
	}
	return residenceProse(text)
}

func residenceUses(uses []oh.Use) []Row {
	result := make([]Row, 0, len(uses))
	for _, use := range uses {
		result = append(result, Row{"task": residenceTask(use.Task), "tree": displayGit(use.Tree), "submission": displayRef(use.Submission)})
	}
	return result
}

func residenceLog(snapshot oh.Snapshot, materials map[int]Row, local bool) []Row {
	result := make([]Row, 0, len(snapshot.Log))
	for _, record := range snapshot.Log {
		display := Row{"step": record.Step, "ref": displayRef(record.Ref)}
		then, known := snapshot.RowAt(record.Step, record.Entry.Task)
		if known {
			display["then"] = residenceJudgment(then)
		}
		if record.Rejection != "" {
			// A refused attempt is evidence of refusal, not an authority
			// for accepting or displaying any of its supplied fields.
			display["rejection"] = record.Rejection
			if known {
				display["entry"] = Row{"task": residenceTask(record.Entry.Task)}
			}
		} else {
			display["kind"], display["entry"] = residenceEntry(record.Entry, local, known && then.Question.MaterialChecker != "")
			if known && record.Entry.Submission != nil {
				display["submissionRef"] = displayRef(then.Ticket)
			}
			if known && record.Entry.Claim != nil {
				display["claimRef"] = displayRef(then.ClaimRef)
			}
			if details := materials[record.Step]; len(details) != 0 {
				display["materials"] = details
			}
			if len(record.Uses) != 0 {
				display["uses"] = residenceUses(record.Uses)
			}
			if len(record.Expired) != 0 {
				expired := make([]string, 0, len(record.Expired))
				for _, task := range record.Expired {
					expired = append(expired, residenceTask(task))
				}
				display["expired"] = expired
			}
		}
		result = append(result, display)
	}
	return result
}
