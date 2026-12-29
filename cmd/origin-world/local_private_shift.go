package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/packs"
)

const privateShiftUsage = `Authorized local operator only:
  origin-world decide-seat --private-shift start --world ID --root PRIVATE --first-drop FIRST/public --second-drop SECOND/public
  origin-world decide-seat --private-shift step --root PRIVATE
Use three separate, existing, empty, absolute locations. Grant and check private access before starting. Each responder uses only their own authorized decide --reply-to location and private --stub. Never send a role name as authority. See docs/private-shift.md.`

func runPrivateShift(ctx context.Context, args []string, out, errOut io.Writer) int {
	usage := func() int { fmt.Fprintln(errOut, privateShiftUsage); return 1 }
	if len(args) == 1 && args[0] == "--help" {
		fmt.Fprintln(errOut, privateShiftUsage)
		return 0
	}
	if len(args) < 3 || len(args)%2 != 1 {
		return usage()
	}
	fields := map[string]string{}
	for i := 1; i < len(args); i += 2 {
		key, value := args[i], args[i+1]
		if fields[key] != "" || value == "" || strings.HasPrefix(value, "--") {
			return usage()
		}
		fields[key] = value
	}
	if fields["--root"] == "" {
		return usage()
	}
	ctx, cancel := context.WithTimeout(ctx, localDecisionTimeout)
	defer cancel()
	e := installedWorldEngine(fields["--root"], entry.Residences{})
	var status entry.PrivateShiftStatus
	var err error
	switch args[0] {
	case "start":
		if len(fields) != 4 || fields["--world"] == "" || fields["--first-drop"] == "" || fields["--second-drop"] == "" {
			return usage()
		}
		status, err = e.OpenPrivateShift(ctx, packs.PrivateShift, fields["--world"], [2]string{fields["--first-drop"], fields["--second-drop"]})
	case "step":
		if len(fields) != 1 {
			return usage()
		}
		status, err = e.ContinuePrivateShift(ctx, packs.PrivateShift)
	default:
		return usage()
	}
	if json.NewEncoder(out).Encode(status) != nil {
		return 1
	}
	if err != nil {
		fmt.Fprintln(errOut, "Private handoff unavailable. Keep the original state. Do not resend or start over.")
		return 1
	}
	return 0
}
