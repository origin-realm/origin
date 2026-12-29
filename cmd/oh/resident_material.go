package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

var (
	errResidentInputPath       = errors.New("Specify a material file path")
	errResidentInputNotRegular = errors.New("The material must be a regular file")
)

const (
	residentBodyFileGuide   = "--body takes the path to a readable UTF-8 body file, not the body text"
	residentStdoutFileGuide = "--stdout takes the path to the independent verifier's original stdout file, not the JSON content"
)

func readResidentInput(path string) ([]byte, error) {
	if path == "" {
		return nil, errResidentInputPath
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errResidentInputNotRegular
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return resident.ReadBytes(f)
}

// A mistaken file argument can contain the entire text. Keep the category of
// the failure without exposing the input path or wrapping the original error.
func readResidentFlagInput(path, guidance string) ([]byte, error) {
	raw, err := readResidentInput(path)
	if err == nil {
		return raw, nil
	}
	var pathError *os.PathError
	var reason string
	switch {
	case errors.Is(err, errResidentInputPath):
		reason = "no file was specified"
	case errors.Is(err, errResidentInputNotRegular):
		reason = "expected a regular file, not a directory"
	case errors.Is(err, os.ErrNotExist):
		reason = "the file does not exist; check the path"
	case errors.Is(err, os.ErrPermission):
		reason = "permission to read the file was denied"
	case errors.Is(err, os.ErrInvalid):
		reason = "the file path is invalid"
	case errors.As(err, &pathError):
		reason = "could not open or read the file; check the path"
	default:
		reason = "the file is not valid UTF-8 or exceeds the 2 MiB per-file limit"
	}
	return nil, fmt.Errorf("%s: %s", guidance, reason)
}

func (cmd command) residentExtract(ctx context.Context, a resident.Archive, s oh.Snapshot, d resident.Detail, o residentOptions) error {
	if o.bodyPiece != residentBodyPieceList && (o.out == "" || o.ticket != "" && strings.TrimSpace(o.out) == "") {
		return errors.New("Use --out to name a new file that does not yet exist. Extraction does not re-encode through shell redirection")
	}
	var ref oh.Ref
	var raw []byte
	var err error
	switch o.kind {
	case "original":
		ref = d.OriginalRef
	case "body":
		if o.ticket != "" {
			raw, ref, err = cmd.pendingMaterialBody(s, d, o.ticket)
			if err != nil {
				return err
			}
		} else if d.Submission != nil {
			ref = d.Submission.Body
		}
	case "stdout", "receipt":
		if d.Native != nil {
			ref = d.Native.OutputRef
			if o.kind == "receipt" {
				ref = d.Native.ReceiptRef
			}
		} else if d.Receipt != nil {
			ref = d.Receipt.Stdout
			if o.kind == "receipt" {
				ref = d.ReceiptRef
			}
		}
	default:
		return errors.New("--kind accepts only original, body, stdout, or receipt")
	}
	if o.ref != "" && oh.Ref(o.ref) != ref {
		if err := a.HistoricalRef(ctx, s, o.id, o.kind, oh.Ref(o.ref)); err != nil {
			if cmd.materialOnly && o.kind == "body" {
				return fmt.Errorf("--ref takes the body digest, not the submission ticket. To extract the submission currently pending review, use --submission: %w", err)
			}
			return err
		}
		ref = oh.Ref(o.ref)
	}
	if ref == "" {
		return errors.New("This task has no material of the requested kind")
	}
	if d.Task.Question.MaterialChecker != "" && o.kind == "receipt" {
		raw, err = resident.NativeReceiptBytes(s, o.id, ref)
	} else if raw == nil {
		raw, err = a.Raw(ctx, ref)
	}
	if err != nil {
		return err
	}
	if o.bodyPiece != 0 {
		return cmd.writeResidentBodyPiece(o, ref, raw)
	}
	if err := saveResidentBytes(o.out, raw); err != nil {
		return err
	}
	return cmd.write(map[string]any{"file": o.out, "sha256": ref, "bytes": len(raw)})
}

func saveResidentBytes(out string, raw []byte) error {
	f, err := os.CreateTemp(filepath.Dir(out), ".oh-take-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(raw)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("Could not save the complete file to %s: %w", out, err)
	}
	if err := os.Link(f.Name(), out); err != nil {
		return fmt.Errorf("Could not write to the new file %s: %w", out, err)
	}
	return nil
}
