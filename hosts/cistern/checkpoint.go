package cistern

import (
	"github.com/origin-realm/origin/nous/resident/attemptstore"
)

// The file-backed attempt repository moved to the product resident tree as
// nous/resident/attemptstore. These aliases and the forwarding constructor keep
// this example's original public API intact, so existing callers — this
// module's own commands, the frozen sensory candidate and the catchment
// experiments — continue to compile and to observe the same on-disk behaviour.
//
// The refusals keep their original inherited wording, including the "cistern:"
// prefix. That wording now lives with the implementation and is preserved
// deliberately: callers match on it and recorded evidence quotes it.
type (
	// AttemptRepository is the product repository type.
	AttemptRepository = attemptstore.AttemptRepository
	// AttemptJournal is the product journal type.
	AttemptJournal = attemptstore.AttemptJournal
)

// OpenAttemptRepository takes an exclusive create-if-absent host lock, then
// validates every existing attempt journal before returning. A stale lock is
// deliberately not removed or repaired automatically.
func OpenAttemptRepository(directory string) (*AttemptRepository, error) {
	return attemptstore.OpenAttemptRepository(directory)
}
