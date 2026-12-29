package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/origin-realm/origin/lab00/counter"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

const packedCertificateUsage = "Usage: oh counter-check pack|unpack --in <absolute-local-file> --out <new-absolute-local-file>. Global options and ledgers are not accepted"

type offlinePackedDirectory interface {
	Close()
	Open(name string) (*os.File, error)
	Publish(name string, raw []byte) error
}

func runPackedCertificate(ctx context.Context, args []string, output io.Writer) error {
	if len(args) != 5 || args[0] != "pack" && args[0] != "unpack" {
		return errors.New(packedCertificateUsage)
	}
	var input, destination string
	switch {
	case args[1] == "--in" && args[3] == "--out":
		input, destination = args[2], args[4]
	case args[1] == "--out" && args[3] == "--in":
		input, destination = args[4], args[2]
	default:
		return errors.New(packedCertificateUsage)
	}
	input, destination = offlinePackedPath(input), offlinePackedPath(destination)
	if input == "" || destination == "" || input == destination {
		return errors.New(packedCertificateUsage)
	}

	// Validate the destination before reading any input. Its directory
	// identity remains pinned through publication.
	out, err := requireOfflinePackedDirectory(filepath.Dir(destination))
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return errors.New("The certificate command only writes to a new file that does not already exist")
	}
	in, err := requireOfflinePackedDirectory(filepath.Dir(input))
	if err != nil {
		return err
	}
	defer in.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	limit := resident.PackedEnvelopeLimit
	if args[0] == "pack" {
		limit = resident.PackedOriginalLimit
	}
	raw, err := readOfflinePackedFile(in, input, limit)
	if err != nil {
		return err
	}
	original := raw
	var result []byte
	if args[0] == "pack" {
		result, err = resident.PackCertificate(original)
	} else {
		original, err = resident.UnpackCertificate(raw)
		result = original
	}
	if err != nil {
		return err
	}
	// The transport layer recognizes the certificate shape. This offline
	// entry also checks the machine grammar, without running the proof.
	var document struct{ Machine string }
	if json.Unmarshal(original, &document) != nil {
		return resident.ErrPackedRejected
	}
	if _, err := counter.Parse(document.Machine); err != nil {
		return resident.ErrPackedRejected
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := rejectOfflinePackedVolumes(filepath.Dir(destination)); err != nil {
		return err
	}
	if err := out.Publish(filepath.Base(destination), result); err != nil {
		return errors.New("Could not publish the complete certificate to a new file; no files were overwritten")
	}
	return json.NewEncoder(output).Encode(map[string]any{
		"bytes": len(result), "meaning": "Packed or unpacked only; not checked, submitted, or certified",
	})
}

func offlinePackedPath(path string) string {
	path = residentCarryPath(path)
	if path == "" {
		return ""
	}
	base := filepath.Base(path)
	if !filepath.IsLocal(base) || strings.Contains(base, ":") || strings.TrimRight(base, " .") != base {
		return ""
	}
	switch strings.ToLower(base) {
	case "history.jsonl", "cut.json", "owner.lock", "host.lock", "residents.jsonl", "auth.json", ".env", "work-scope.txt":
		return ""
	}
	return path
}

func offlinePackedAncestors(dir string) []string {
	var paths []string
	for {
		paths = append(paths, dir)
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	slices.Reverse(paths)
	return paths
}

func requireOfflinePackedDirectory(dir string) (offlinePackedDirectory, error) {
	clean, info := residentScopeDirectory(dir)
	if info == nil {
		return nil, errors.New("The certificate command requires an existing ordinary local directory; it does not follow links or enter ledgers")
	}
	root, err := openOfflinePackedDirectory(clean, info)
	if err != nil {
		return nil, errors.New("Could not open the local certificate directory reliably")
	}
	if err := rejectOfflinePackedVolumes(clean); err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

func rejectOfflinePackedVolumes(dir string) error {
	const refused = "The offline certificate command does not read or write material ledgers or host directories"
	for _, ancestor := range offlinePackedAncestors(dir) {
		for _, mark := range []string{"history.jsonl", "cut.json", "owner.lock", "host.lock", "residents.jsonl"} {
			if _, err := os.Lstat(filepath.Join(ancestor, mark)); !errors.Is(err, os.ErrNotExist) {
				return errors.New(refused)
			}
		}
		materials := filepath.Join(ancestor, "materials")
		info, err := os.Lstat(materials)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || info.IsDir() && residentScopeFileInfo(materials, true) == nil || info.Mode()&os.ModeSymlink != 0 {
			return errors.New(refused)
		}
		if info.IsDir() {
			if _, err := os.Lstat(filepath.Join(materials, "resident")); !errors.Is(err, os.ErrNotExist) {
				return errors.New(refused)
			}
		}
	}
	return nil
}

func readOfflinePackedFile(parent offlinePackedDirectory, path string, limit int) ([]byte, error) {
	info := residentScopeFileInfo(path, false)
	if info == nil {
		return nil, errors.New("Input must be an ordinary local file reached without following links")
	}
	if info.Size() > int64(limit) {
		return nil, fmt.Errorf("%w: input file", resident.ErrPackedUnfinished)
	}
	f, err := parent.Open(filepath.Base(path))
	if err != nil {
		return nil, errors.New("Could not read the certificate input")
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !residentScopeRegularFile(actual) || !os.SameFile(info, actual) {
		return nil, errors.New("The input is not the same ordinary file that was checked")
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, errors.New("Could not read the complete certificate input")
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("%w: input file", resident.ErrPackedUnfinished)
	}
	return raw, nil
}
