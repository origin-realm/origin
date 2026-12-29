// Package bundleview defines the private portable-launcher protocol. It
// deliberately has no dependencies on the ledger, desktop, or model code.
package bundleview

const protocol = "origin-internal-read-bundle-v1"

const Verb = "--" + protocol

// WorldManifest selects the installed-world carry format. Its presence only
// routes the drop; the adjacent CLI must verify the entire declared lineage.
const WorldManifest = "world-bundle.json"

// The private console receives a data path rather than interpolating it into
// the conhost command (which expands environment references).
const TaskCarryWindow = "--task-handoff-window"

const (
	BadUsage    = 2
	Unreadable  = 3
	Unavailable = 4
)

// Diagnostic never formats a child error, a material path, or bundle text.
