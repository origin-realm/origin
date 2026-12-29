package entry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

type localSeatTrial struct {
	claim     string
	claimFile os.FileInfo
	offered   pack.LocalChoice
	check     func() error
}

func newLocalSeatTrial(book, physical, seat string, at int, prefix string, offered pack.LocalChoice, check func() error) *localSeatTrial {
	// No pathname casing or session ID: a new connection to the same
	// physical book, seat and cut must not create a second opportunity.
	pin := localDecisionMark("", "", "", physical, seat, at, prefix, nil)
	name := "decision-trial-" + strings.TrimPrefix(pin, localDecisionBindingPrefix) + ".private"
	return &localSeatTrial{claim: meta(book, name), offered: offered, check: check}
}

func (trial *localSeatTrial) available() bool {
	if err := timeline.CheckPortableDirectory(filepath.Dir(trial.claim)); err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	_, err := os.Lstat(trial.claim)
	return errors.Is(err, os.ErrNotExist)
}

// An ordinary trial leaves only an empty claim. A sealed comparison
// shares the same exclusive slot but first persists its bounded plan.
func localSeatChoiceReply(choice string) ([]byte, error) {
	return json.Marshal(struct {
		Choice string `json:"choice"`
	}{choice})
}

func (trial *localSeatTrial) project(ctx context.Context, choice string) (json.RawMessage, error) {
	return trial.projectClaimed(ctx, choice, nil)
}

// Even an interrupted claim consumes the slot. This is host consistency,
// not an access-control boundary. Neither form stores a projection here.
func (trial *localSeatTrial) projectClaimed(ctx context.Context, choice string, plan []byte) (json.RawMessage, error) {
	reply, err := localSeatChoiceReply(choice)
	if err != nil {
		return nil, err
	}
	native, err := trial.offered.Record(reply)
	if err != nil {
		return nil, err
	}
	if err := trial.check(); err != nil {
		return nil, err
	}
	dir := filepath.Dir(trial.claim)
	control := filepath.Dir(dir)
	for _, part := range []string{control, dir} {
		if err := timeline.CheckPortableDirectory(part); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err := os.Mkdir(part, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if err := timeline.CheckPortableDirectory(part); err != nil {
			return nil, err
		}
	}
	if err := trial.check(); err != nil {
		return nil, err
	}
	if err := timeline.CheckPortableDirectory(dir); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(trial.claim, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil, bad("This turn's trial opportunity has already been used; there is no result to read again")
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if len(plan) > 0 {
		if _, err := file.Write(plan); err != nil {
			return nil, err
		}
		trial.claimFile, err = file.Stat()
		if err != nil {
			return nil, err
		}
	}
	if err := file.Sync(); err != nil {
		return nil, err
	}
	for _, parent := range []string{dir, control, filepath.Dir(control)} {
		if err := syncForecastDirectory(parent); err != nil {
			return nil, err
		}
	}
	if err := timeline.RecheckPortableFile(file); err != nil {
		return nil, err
	}
	if err := trial.check(); err != nil {
		return nil, err
	}
	next, err := trial.offered.Trial.Next(ctx, native)
	if err != nil {
		return nil, err
	}
	if len(next) == 0 || len(next) > localQuestionLimit || !trial.offered.Trial.Valid(choice, next) {
		return nil, bad("The trial has no next question that can be made public")
	}
	return next, nil
}

func (trial *localSeatTrial) sameComparisonClaim(plan []byte) bool {
	file, err := timeline.OpenPortableFile(filepath.Dir(trial.claim), filepath.Base(trial.claim))
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || trial.claimFile == nil || !os.SameFile(trial.claimFile, info) {
		return false
	}
	got, err := io.ReadAll(io.LimitReader(file, int64(len(plan))+1))
	return err == nil && bytes.Equal(got, plan) && timeline.RecheckPortableFile(file) == nil
}

func checkLocalSeatTrialCut(ctx context.Context, book string, original os.FileInfo, reader *timeline.Session, at int, digest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := timeline.CheckPortableDirectory(book); err != nil {
		return err
	}
	if err := localSameBook(book, original); err != nil {
		return err
	}
	h, prefix, err := reader.VerifyPrefix(book, at)
	if err != nil || len(h.States) != at+1 || prefix != digest || h.Digest != digest || localSameBook(book, original) != nil {
		return staleLocalHead
	}
	if err := localDecisionSeatReady(book, &at); err != nil {
		return err
	}
	return ctx.Err()
}
