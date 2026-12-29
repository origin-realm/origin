package timeline

import (
	"sync"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
)

type appendMemory struct {
	mu     sync.Mutex
	parked *parkedTimeline
}

type parkedTimeline struct {
	cut     cut
	stone   *chronos.ParkedAnchoredJournal
	runtime *kernel.Runtime
	hosted  *kernel.HostedRealm
	rule    Rule
	advance *writerAdvanceState
	history History
}

// The law captured by the runtime keeps this state across park and reopen.
type writerAdvanceState struct {
	active  bool
	refused error
}
