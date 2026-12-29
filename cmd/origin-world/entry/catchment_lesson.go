package entry

import (
	"context"
	"encoding/json"
	"path/filepath"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// LocalGenesisImport selects one existing donor in the installed world's
// own history library. The selector is not a public Request or change field.
type LocalGenesisImport struct {
	History string
	Digest  string
}

// LocalCatchmentLesson is the original local import selector name.
type LocalCatchmentLesson = LocalGenesisImport

// ForkWithCatchmentLesson preserves the original API. The selected program,
// not the selector name, decides whether it supports an import.
func (e Engine) ForkWithCatchmentLesson(ctx context.Context, r Request, local LocalCatchmentLesson, send Emit) error {
	return e.ForkWithGenesisImport(ctx, r, local, send)
}

func (e Engine) ForkWithGenesisImport(ctx context.Context, r Request, local LocalGenesisImport, send Emit) error {
	if _, installed := e.worldFactories(); !installed ||
		e.LocalTaskRuleID != "" || e.LocalWinterRuleID != "" || len(e.WorldDirs) != 0 || e.Residences.Identity() != "" {
		return bad("Lessons can be borrowed only at the fork entry point of a built-in local native world")
	}
	if !valid(r.History) || !valid(r.Name) || !valid(local.History) ||
		r.Name == r.History || r.Name == local.History || !nativeRootPattern.MatchString(local.Digest) {
		return bad("Explicitly select the direct parent, new history, source history in the same store, and the source full-history root shown by inspect")
	}
	if r.At == nil || *r.At != 0 || r.Change != nil || r.Input != nil || r.ReplaceInput != nil ||
		r.BorrowActions != nil || r.SourceDigest != nil || r.Model != "" || r.Seat != "" ||
		r.Provider != "" || r.Limit != "" || r.Commit {
		return bad("A lesson can be borrowed only at step 0, and cannot be combined with edits, another borrow, or input")
	}
	return e.doWithGenesisImport(ctx, "fork", r, nil, nil, nil, &local, send)
}

func (program worldProgram) readGenesisFork(event timeline.Event) (*timeline.VerifiedFork, error) {
	capability, ok := program.law.GenesisImport()
	if !ok || event.Kind != "fork" || event.Step != 0 {
		return nil, nil
	}
	record, err := capability.ReadVerifiedFork(event)
	if err != nil || record != nil && (object(event.Payload) != nil ||
		!ordinaryInput(event.Payload) || !nativeRootPattern.MatchString(record.SourceDigest)) {
		return nil, bad("Cannot identify the recorded step-0 lesson source")
	}
	return record, nil
}

// A scalar private record can be indistinguishable from an old public
// control if a replacement discards the authored reservation. Without the
// reservation, only the structure of non-scalar records can protect them.
func reservedGenesisFork(w pack.World, at int, raw []byte) bool {
	if at != 0 || w.PrivateForkKey == "" {
		return false
	}
	var fields map[string]json.RawMessage
	return json.Unmarshal(raw, &fields) == nil && fields[w.PrivateForkKey] != nil
}

func (program worldProgram) allowsOrdinaryFork(at int, change []byte) error {
	if err := program.world.AllowsFork(at, change); err != nil {
		return err
	}
	record, err := program.readGenesisFork(timeline.Event{Kind: "fork", Step: at, Payload: change})
	if err != nil || record != nil || reservedGenesisFork(program.world, at, change) {
		return bad("An ordinary change cannot provide a lesson source; it must be verified by the local entry point")
	}
	return nil
}

func prepareGenesisImport(ctx context.Context, program worldProgram, session *timeline.Session, parent string, local LocalGenesisImport) (nativeRunInput, error) {
	capability, ok := program.law.GenesisImport()
	if !ok || program.world.BindSources != nil {
		return nativeRunInput{}, bad("The selected built-in native program does not enable lesson borrowing")
	}
	if err := ctx.Err(); err != nil {
		return nativeRunInput{}, err
	}
	donor, err := filepath.Abs(filepath.Join(filepath.Dir(parent), local.History))
	if err != nil || timeline.CheckPortableDirectory(donor) != nil {
		return nativeRunInput{}, bad("Source must be an exact ordinary history directory in the same store")
	}
	donorIdentity, err := localBookIdentity(donor)
	if err != nil {
		return nativeRunInput{}, bad("Cannot verify the selected source history")
	}
	source, err := session.Verify(donor)
	if err != nil || source.Digest != local.Digest {
		return nativeRunInput{}, bad("Cannot verify the complete native source history, or the selected full-history root has changed")
	}
	change, err := capability.EncodeVerifiedSource(source)
	if err != nil {
		return nativeRunInput{}, bad(err.Error())
	}
	if object(change) != nil || !ordinaryInput(change) {
		return nativeRunInput{}, bad("The program did not encode exactly one valid native lesson record")
	}
	record, err := program.readGenesisFork(timeline.Event{Kind: "fork", Step: 0, Payload: change})
	if err != nil || record == nil || record.SourceDigest != source.Digest {
		return nativeRunInput{}, bad("The lesson source encoded by the program differs from the full-history root just verified")
	}
	parent, err = filepath.Abs(parent)
	if err != nil || timeline.CheckPortableDirectory(parent) != nil {
		return nativeRunInput{}, bad("Direct parent must be an exact ordinary history directory in the same store")
	}
	parentIdentity, err := localBookIdentity(parent)
	if err != nil {
		return nativeRunInput{}, bad("Cannot verify the selected direct parent")
	}
	_, prefix, err := session.VerifyPrefix(parent, 0)
	if err != nil {
		return nativeRunInput{}, bad("Cannot verify the direct parent's native step-0 record")
	}
	if err := localSameBook(donor, donorIdentity); err != nil {
		return nativeRunInput{}, bad("The selected source history changed during verification")
	}
	return nativeRunInput{
		expectedForkPrefix: prefix, forkChange: change, forkParent: parentIdentity, genesisSourceRoot: record.SourceDigest,
	}, nil
}
