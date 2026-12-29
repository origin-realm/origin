package main

import (
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/internal/bundleview"
)

// unavailableReviewCommand recognizes withdrawn launcher protocol arguments
// without inspecting a caller's ordinary options or reading any material.
func unavailableReviewCommand(args []string) int {
	if len(args) == 0 {
		return 0
	}
	if args[0] == bundleview.TaskCarryWindow {
		if len(args) == 1 {
			return bundleview.Unavailable
		}
		return bundleview.BadUsage
	}
	if len(args) > 1 && (args[0] == "--json" || args[0] == "--portable-window") && portableReviewVerb(args[1]) {
		return bundleview.BadUsage
	}
	if !portableReviewVerb(args[0]) {
		return 0
	}
	if len(args) != 2 || args[0] != bundleview.Verb || args[1] == "" || strings.HasPrefix(args[1], "-") {
		return bundleview.BadUsage
	}
	return bundleview.Unavailable
}

func portableReviewVerb(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	return name == bundleview.Verb
}
