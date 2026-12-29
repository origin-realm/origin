package kernel

import (
	"context"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

type ArchiveResumeRequest struct {
	ArchivePath string
	JournalPath string
	Expected    chronos.JournalArchiveIdentity
	Limits      chronos.JournalArchiveLimits
}
type ArchiveResumeResult struct {
	Runtime *Runtime
	Stone   *chronos.Ledger // Caller owns Release on success.
}

type archiveResumeOps struct {
	materialize func(context.Context, string, string, chronos.JournalArchiveIdentity, chronos.JournalArchiveLimits) error
	resume      func(*genesis.SummonedRealm, spec.RunID, spec.SelfID, RuntimeBindings, *chronos.Ledger) (*Runtime, error)
	release     func(*chronos.Ledger) error
}

// ResumeRuntimeFromArchive materializes every byte, recalls all records, and
// performs existing full replay. Cancellation cannot interrupt synchronous replay.
func ResumeRuntimeFromArchive(ctx context.Context, realm *genesis.SummonedRealm, run spec.RunID, resident spec.SelfID, bindings RuntimeBindings, request ArchiveResumeRequest) (ArchiveResumeResult, error) {
	return resumeRuntimeFromArchive(ctx, realm, run, resident, bindings, request, archiveResumeOps{chronos.MaterializeJournalArchive, ResumeRuntime, (*chronos.Ledger).Release})
}

func resumeRuntimeFromArchive(ctx context.Context, realm *genesis.SummonedRealm, run spec.RunID, resident spec.SelfID, bindings RuntimeBindings, request ArchiveResumeRequest, ops archiveResumeOps) (result ArchiveResumeResult, err error) {
	defer func() {
		if err != nil {
			result = ArchiveResumeResult{}
			err = fmt.Errorf("kernel: archive resume from %q to %q: %w", request.ArchivePath, request.JournalPath, err)
		}
	}()
	if ctx == nil {
		return result, chronos.ErrJournalArchiveInput
	}
	if err = ops.materialize(ctx, request.ArchivePath, request.JournalPath, request.Expected, request.Limits); err != nil {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	stone, err := chronos.RecallFromJournal(request.JournalPath)
	if err != nil {
		return result, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, ops.release(stone))
		}
	}()
	if stone.Count() != 0 {
		return result, errors.New("kernel: archive resume refuses legacy records")
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	live, err := ops.resume(realm, run, resident, bindings, stone)
	if err != nil {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	return ArchiveResumeResult{live, stone}, nil
}
