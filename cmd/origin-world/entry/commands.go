package entry

import "encoding/json"

// Adapted from ORIGIN worldpack Phase 1a daemon/commands.go (2026-12-03).
// The seven v1 rows drive the CLI and HTTP. World capabilities still come
// from installed packs, never from a daemon profile or this table.
type Arg struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Required bool   `json:"required,omitempty"`
}

type Command struct {
	Name   string `json:"name"`
	Alias  string `json:"alias"`
	Kind   string `json:"kind"`
	Args   []Arg  `json:"args"`
	Output string `json:"output"`
	Gate   string `json:"gate"`
}

func opt(name, kind string) Arg      { return Arg{Name: name, Kind: kind} }
func required(name, kind string) Arg { a := opt(name, kind); a.Required = true; return a }

func Commands() []Command {
	world, history := required("world", "string"), opt("history", "string")
	to, interval := opt("to", "integer"), opt("interval_ms", "integer")
	return []Command{
		{"list", "ls", "read", []Arg{opt("world", "string"), history}, "catalog", "Lists histories, writers, the world's configurable options, and seats."},
		{"run", "start", "mutate", []Arg{world, history, to, opt("input", "object"), interval}, "step, end", "to is an absolute endpoint; if omitted, the history runs until stopped or the world ends."},
		{"stop", "halt", "mutate", []Arg{world, history}, "stop", "Requests a stop between steps; the run's end step takes precedence."},
		{"show", "inspect", "read", []Arg{world, history, opt("at", "integer"), opt("from", "integer"), to, opt("where", "string"), opt("level", "string"), opt("keys", "string"), opt("other", "string")}, "view, answer, paired-view", "Use where, level, or comma-separated keys to read the declared quantities at one step. If omitted, it returns status and events as before. If other is set, explicitly select a direct-parent history and one direct child, and use only at and keys to read both at the same step."},
		{"fork", "branch", "mutate", []Arg{world, history, required("at", "integer"), required("name", "string"), opt("change", "object"), opt("seen_parent", "object"), opt("replace_input", "object"), opt("source_digest", "string"), opt("borrow_actions", "object"), to, interval}, "fork[, step, end]", "at is the number of completed steps; to change the 10th action, pass 9. A regular branch may include seen_parent:{through,digest} for the parent history you verified, allowing unchanged continuation; to only sets how far the child history advances. replace_input replaces only the next step, then reapplies the parent ledger's inputs unchanged through to; source_digest can verify the full root of the parent ledger at its endpoint. borrow_actions explicitly selects the source {history,from,to,digest,base_digest} inclusive range and tries its actions after the direct-parent cut; do not also pass to or change."},
		{"compare", "diff", "read", []Arg{world, history, required("other", "string"), opt("at", "integer")}, "comparison", "The difference is other minus this history. If at is omitted, compare multiple histories using comma-separated names. When at is set, explicitly select a direct-parent history and the child history in other; it reads through that step and creates comparison material you can carry back."},
		{"connect", "link-model", "mutate", []Arg{world, history, to, required("seat", "string"), required("provider", "string"), required("model", "string"), required("limit_usd", "string"), opt("commit", "boolean")}, "error", "Retains the v1 parameters; this version does not connect to models or incur charges."},
	}
}

func Lookup(name string) (Command, bool) {
	for _, cmd := range Commands() {
		if cmd.Name == name || cmd.Alias == name {
			return cmd, true
		}
	}
	return Command{}, false
}

func (c Command) Field(key string) (Arg, bool) {
	for _, a := range c.Args {
		if a.Name == key {
			return a, true
		}
	}
	return Arg{}, false
}

// DecodeRequest is used by all transports. In particular a misspelled or
// null stopping condition cannot silently become an unbounded run.
func (c Command) DecodeRequest(data []byte) (Request, error) {
	var req Request
	var fields map[string]json.RawMessage
	if object(data) != nil || json.Unmarshal(data, &fields) != nil {
		return req, bad("Send a JSON object; duplicate fields are not allowed.")
	}
	for key, value := range fields {
		arg, ok := c.Field(key)
		if !ok {
			return req, bad("This command does not accept the supplied arguments; see docs/reference/README.md.")
		}
		if string(value) == "null" || arg.Kind == "object" && object(value) != nil {
			return req, bad("Check the type of " + key + ": it must not be null, and objects must not contain duplicate fields.")
		}
	}
	for _, arg := range c.Args {
		if arg.Required && fields[arg.Name] == nil {
			return req, bad("Missing parameter " + arg.Name + "; complete it according to the command table.")
		}
	}
	if strict(data, &req) != nil {
		return req, bad("Parameter type mismatch; check the command table for the expected integer, string, or object type.")
	}
	if c.Name == "show" && fields["other"] != nil {
		if req.Other == "" {
			return req, bad("other must explicitly name one non-empty direct-child history.")
		}
		// The dispatcher rejects location selectors. Only decoding can
		// distinguish an explicitly empty selector from an omitted one.
		if (fields["where"] != nil && req.Where == "") || (fields["level"] != nil && req.Level == "") {
			return req, pairedShowSelectors
		}
	}
	return req, nil
}
