package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/nativeio"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const separateTempPrefix = ".separate-"

type separateConfig struct {
	Root       string            `json:"root"`
	World      string            `json:"world"`
	History    string            `json:"history"`
	Rule       string            `json:"rule"`
	Successors []string          `json:"successors,omitempty"`
	Private    string            `json:"private"`
	Seats      map[string]string `json:"seats"`
}

func loadSeparateConfig(path string) (separateConfig, error) {
	var cfg separateConfig
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !filepath.IsLocal(filepath.Base(path)) {
		return cfg, errors.New(separateUsage)
	}
	raw, err := readSeparateFile(filepath.Dir(path), filepath.Base(path), 64<<10)
	if err != nil {
		return cfg, errors.New("Could not read the local host configuration")
	}
	fields, err := separateObject(raw)
	if err != nil {
		return cfg, errors.New("The host configuration must be a UTF-8 JSON object with unique fields")
	}
	for key := range fields {
		switch key {
		case "root", "world", "history", "rule", "successors", "private", "seats":
		default:
			return cfg, errors.New("The host configuration contains an unknown field")
		}
	}
	if _, err := separateObject(fields["seats"]); err != nil || json.Unmarshal(raw, &cfg) != nil ||
		!nativeio.ValidName(cfg.World) || !nativeio.ValidName(cfg.History) || len(cfg.Seats) == 0 {
		return cfg, errors.New("The host configuration must explicitly select a world, history, root rule, private directory, and every seat")
	}
	cfg.Root = filepath.FromSlash(cfg.Root)
	cfg.Private = filepath.FromSlash(cfg.Private)
	cfg.Rule = filepath.FromSlash(cfg.Rule)
	for i, path := range cfg.Successors {
		cfg.Successors[i] = filepath.FromSlash(path)
	}
	for key, path := range cfg.Seats {
		cfg.Seats[key] = filepath.FromSlash(path)
	}
	return cfg, nil
}

// Compare actual ancestor identities after checking every path component.
// This catches both nested paths and aliases of one local folder.
func separateDirectories(cfg separateConfig, configPath string, seats []string) (map[string]string, error) {
	writable := []string{cfg.Private}
	for _, key := range seats {
		writable = append(writable, cfg.Seats[key])
	}
	protected := []string{cfg.Root}
	for _, path := range append([]string{configPath, cfg.Rule}, cfg.Successors...) {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || !filepath.IsLocal(filepath.Base(path)) {
			return nil, errors.New("The configuration and explicitly selected rule must be regular absolute files")
		}
		protected = append(protected, filepath.Dir(path))
	}

	dirs := make(map[string]string)
	idOf := func(path string) (string, error) {
		if id, ok := dirs[path]; ok {
			return id, nil
		}
		id, err := entry.LocalTaskDirectoryID(path)
		if err == nil {
			dirs[path] = id
		}
		return id, err
	}
	ownerIDs := make(map[string]bool)
	for _, path := range writable {
		id, err := idOf(path)
		if err != nil || ownerIDs[id] {
			return nil, errors.New("The private directory and every seat directory must be distinct, existing regular absolute directories")
		}
		ownerIDs[id] = true
	}
	ancestorHit := func(path string, stopIDs map[string]bool) bool {
		for {
			id, err := idOf(path)
			if err != nil || stopIDs[id] {
				return true
			}
			parent := filepath.Dir(path)
			if path == parent {
				return false
			}
			path = parent
		}
	}
	for _, path := range protected {
		if ancestorHit(path, ownerIDs) {
			return nil, errors.New("Channels and private directories must not contain the source ledger, configuration, or rule")
		}
	}
	rootID, err := idOf(cfg.Root)
	if err != nil {
		return nil, errors.New("The source ledger root must be a regular local directory")
	}
	ownerIDs[rootID] = true
	for _, path := range writable {
		if path == filepath.Dir(path) || ancestorHit(filepath.Dir(path), ownerIDs) {
			return nil, errors.New("The source ledger, private directory, and every seat channel must not overlap")
		}
	}
	if _, err := idOf(filepath.Join(cfg.Root, cfg.World, cfg.History)); err != nil {
		return nil, errors.New("Seats may read only an existing, explicitly selected local source ledger")
	}
	return dirs, nil
}

func recheckSeparateDirectories(dirs map[string]string) error {
	for path, expected := range dirs {
		actual, err := entry.LocalTaskDirectoryID(path)
		if err != nil || actual != expected {
			return errors.New("The source ledger or a host-bound directory changed; this run will not continue")
		}
	}
	return nil
}

func readSeparateRule(path string) ([]byte, error) {
	if filepath.Ext(path) != ".star" {
		return nil, errors.New("The rule must be a .star file")
	}
	return readSeparateFile(filepath.Dir(path), filepath.Base(path), trustedRuleSourceLimit)
}

func readSeparateState(cfg separateConfig, seats []string, binding string) (separateState, error) {
	var state separateState
	raw, err := readSeparateFile(cfg.Private, separateStateName, 512<<10)
	if errors.Is(err, os.ErrNotExist) {
		files, err := os.ReadDir(cfg.Private)
		if err != nil {
			return state, errors.New("Could not inspect the new host private directory")
		}
		for _, file := range files {
			if file.Name() != separateLockName && !strings.HasPrefix(file.Name(), separateTempPrefix) {
				return state, errors.New("The new host's private directory must be empty; existing files are not taken over")
			}
		}
		if err := checkNewSeparateChannels(cfg, seats); err != nil {
			return state, err
		}
		return separateState{Version: 1, Binding: binding}, nil
	}
	if err != nil || json.Unmarshal(raw, &state) != nil || state.Version != 1 || state.Binding != binding {
		return state, errors.New("An existing private response does not match the explicitly selected source ledger, source, or channel; it cannot be reused")
	}
	return state, nil
}

func checkNewSeparateChannels(cfg separateConfig, seats []string) error {
	for _, key := range seats {
		files, err := os.ReadDir(cfg.Seats[key])
		if err != nil || len(files) != 0 {
			return errors.New("Each new separate-seat guest channel must be empty; existing files are not taken over")
		}
	}
	return nil
}

func readSeparateFile(dir, name string, limit int) ([]byte, error) {
	file, err := timeline.OpenPortableFile(dir, name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	after, err := file.Stat()
	if err != nil || len(raw) > limit || int64(len(raw)) != before.Size() ||
		after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return nil, errors.New("unstable or oversized separate file")
	}
	return raw, timeline.RecheckPortableFile(file)
}

func readSeparateMessage(ctx context.Context, dir, name string, limit int) ([]byte, error) {
	release, err := lockSeparateGate(ctx, dir, false)
	if err != nil {
		return nil, err
	}
	if release != nil {
		defer release()
	}
	return readSeparateFile(dir, name, limit)
}

func writeSeparateFile(dir, name string, value any) error {
	return writeSeparateFileContext(context.Background(), dir, name, value)
}

func writeSeparateFileContext(ctx context.Context, dir, name string, value any) error {
	raw, err := separateJSONLine(value)
	if err != nil {
		return err
	}
	if err := timeline.CheckPortableDirectory(dir); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, separateTempPrefix)
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	// Public access is determined by each seat's directory. The state and
	// lock stay in the separately protected host directory.
	if name == separateViewName {
		if err := file.Chmod(0644); err != nil {
			file.Close()
			return err
		}
	}
	_, err = file.Write(raw)
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	if name == separateViewName || name == separateAnswerName {
		release, gateErr := lockSeparateGate(ctx, dir, true)
		if gateErr != nil {
			return gateErr
		}
		if release != nil {
			defer release()
		}
	}
	// Never replace a link, device, or other non-file at a fixed name.
	if existing, err := timeline.OpenPortableFile(dir, name); err == nil {
		if err := existing.Close(); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := separateWaitContextErr(ctx); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(dir, name))
}

func separateJSONLine(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	return append(raw, '\n'), err
}

func separateFingerprint(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
