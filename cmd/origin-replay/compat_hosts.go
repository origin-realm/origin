package main

import (
	"path/filepath"
	"runtime"
	"strings"

	"github.com/origin-realm/origin/proto/spec"
)

const (
	tidewatchSeal   spec.Hash = "sha256:f752fcd43c202d100db097ee7b54a2e4f2c470fbf93450b88d4caef5d574c619"
	bellQuaySeal    spec.Hash = "sha256:6dec2c3d6ee732049ba5f21ccebabd22a9df07189a0106bb71129588d47047b9"
	basaltwatchSeal spec.Hash = "sha256:370e021d07b2a937d5b9359e029bbfb6cb0379b507e7f4f6d60185cacfe3ac45"
	septemberWorld  spec.Hash = "sha256:55191b9528974f23c076e053aa6c91f40e95f2051032419243fbe60dbff3dd78"
	septemberOps    spec.Hash = "sha256:6e5dbb1499479707fc3d5baa92d26bdbbeccc9cf38d86bca5f617de9856c4e8f"
)

func (o compatOptions) hostNext(report *compatReport, journal string) string {
	switch journal {
	case atlasOutboxName:
		return "To replay these events, use this file as -events with its matching ATLAS world and moments.jsonl. See origin-replay compat -h."
	case dlcRegistryName:
		return "Use the original resident DLC host to establish artifact custody and authorization. Do not append registry rows to a world journal."
	}
	const notBundled = "This release does not include the original host. "
	hash := report.ContentHash
	if hash != tidewatchSeal && hash != bellQuaySeal && hash != basaltwatchSeal {
		return ""
	}
	if hash == basaltwatchSeal && (journal != residentName || report.SourceSHA256 != septemberWorld ||
		report.Companion == nil || report.Companion.SHA256 != septemberOps) {
		return notBundled + "To resume the archived Basaltwatch cut, supply a version-matched native host and the exact retained 2026-09-27 phase-two world.jsonl and operations.jsonl pair."
	}
	if o.reference == "" && hash != basaltwatchSeal {
		return notBundled + "Check the primary journal against a separately retained original (-reference) before continuing with a version-matched native host you supply."
	}
	copyDir := o.out
	if copyDir == "" {
		copyDir = o.check
	}
	if copyDir == "" {
		return notBundled + "Use -out to make a separate copy before opening this journal with a version-matched native host you supply."
	}
	copyDir, err := filepath.Abs(copyDir)
	if err != nil {
		return notBundled + "Use an absolute path for the verified copy and inspect it with a version-matched native host you supply."
	}
	intro := notBundled + "Keep the conversion receipt; use only the copy at " + hostQuote(copyDir) + ". "
	switch hash {
	case basaltwatchSeal:
		return intro + "Use a version-matched Basaltwatch host you supply. It must check the retained journal pair " +
			"before writing a fresh resumed copy; then verify the new copy with that host."
	case bellQuaySeal:
		return intro + "Open the copy with a version-matched Bell Quay host you supply. Choose only a move it offers and stop at a finished visit."
	default:
		return intro + "Use a version-matched Tidewatch host you supply. Verify the copy with that host before continuing and verify it again afterward."
	}
}

func hostQuote(path string) string {
	if runtime.GOOS == "windows" {
		return "'" + strings.ReplaceAll(path, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(path, "'", "'\"'\"'") + "'"
}
