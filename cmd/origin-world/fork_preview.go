package main

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

// The local preview has no destination. It does not pass through the shared
// write request decoder or generic command dispatch.
func previewTrustedTaskFork(ctx context.Context, root, ruleFile, forkFile string, nextFiles []string, fields map[string]json.RawMessage, workRoot string, emit entry.Emit) error {
	var world, history string
	if err := json.Unmarshal(fields["world"], &world); err != nil || !strings.HasPrefix(world, "task-") || ruleFile == "" || forkFile == "" {
		return entry.Invalid("Fork preview requires an explicitly selected local task-v1 world, root rule, and --trusted-fork successor")
	}
	if raw := fields["history"]; raw != nil {
		if err := json.Unmarshal(raw, &history); err != nil {
			return entry.Invalid("Fork preview requires a valid source history name")
		}
	}
	at, err := strconv.Atoi(string(fields["at"]))
	if err != nil || at < 0 || fields["change"] == nil {
		return entry.Invalid("Fork preview requires explicit --at and a --change containing only law")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A path error or a rule diagnostic may include a private pathname
	// or source text. Preview reports no such details.
	loadError := entry.Invalid("Fork preview could not load the explicitly selected task-v1 rule chain; check the world, order, and source files")
	if workRoot != "" {
		host, err := loadResidentForkHost(root, workRoot, ruleFile, forkFile, nextFiles)
		if err != nil {
			return loadError
		}
		e := host.bind(entry.Engine{Root: root})
		return e.PreviewTaskForkWithProposals(ctx, world, history, at, fields["change"], workRoot, host.selectedSuccessorSource, emit)
	}
	e, err := trustedWorldEngine(root, ruleFile, forkFile, "", true, nextFiles...)
	if err != nil || e.LocalTaskRuleID != world {
		return loadError
	}
	return e.PreviewTaskFork(ctx, world, history, at, fields["change"], emit)
}
