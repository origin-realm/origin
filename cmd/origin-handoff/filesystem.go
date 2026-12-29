package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

func localPath(name string) (string, error) {
	absolute, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		volume := filepath.VolumeName(absolute)
		if len(volume) != 2 || volume[1] != ':' {
			return "", errors.New("use an ordinary local drive path")
		}
		for _, part := range strings.Split(strings.TrimPrefix(absolute[len(volume):], `\`), `\`) {
			if strings.Contains(part, ":") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || deviceName(part) {
				return "", fmt.Errorf("unsafe local path component %q", part)
			}
		}
	}
	return absolute, nil
}

func ordinaryDirectory(directory string) error {
	absolute, err := localPath(directory)
	if err != nil {
		return err
	}
	var parents []string
	for name := absolute; ; name = filepath.Dir(name) {
		parents = append(parents, name)
		if filepath.Dir(name) == name {
			break
		}
	}
	slices.Reverse(parents)
	for _, name := range parents {
		info, err := os.Lstat(name)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("not an ordinary directory: %s", name)
		}
	}
	return nil
}

func newOutput(name string) (string, error) {
	absolute, err := localPath(name)
	if err != nil {
		return "", err
	}
	if err := ordinaryDirectory(filepath.Dir(absolute)); err != nil {
		return "", err
	}
	if _, err := os.Lstat(absolute); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("output already exists: %s", absolute)
	}
	return absolute, nil
}

func readRegular(name string, limit int64, source bool) ([]byte, error) {
	absolute, err := localPath(name)
	if err != nil {
		return nil, err
	}
	if err := ordinaryDirectory(filepath.Dir(absolute)); err != nil {
		return nil, err
	}
	before, err := os.Lstat(absolute)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || source && before.Mode().Perm()&0o111 != 0 {
		return nil, fmt.Errorf("not an ordinary permitted file: %s", absolute)
	}
	if before.Size() > limit {
		return nil, fmt.Errorf("file exceeds the handoff size limit: %s", absolute)
	}
	f, err := os.Open(absolute)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(before, opened) || opened.Size() != before.Size() {
		return nil, fmt.Errorf("file changed while opening it: %s", absolute)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != opened.Size() {
		return nil, fmt.Errorf("file size changed while reading it: %s", absolute)
	}
	return data, nil
}

func writeNewFile(target string, data []byte) (err error) {
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return err
	}
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		err = errors.Join(err, os.Remove(target))
	}
	return err
}

func publishSource(target string, inv inventory, invData []byte, files map[string][]byte) (err error) {
	if err := ordinaryDirectory(filepath.Dir(target)); err != nil {
		return err
	}
	if err := os.Mkdir(target, 0o700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(target))
		}
	}()
	stage, err := os.MkdirTemp(target, ".origin-handoff-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	for _, file := range inv.Files {
		name := filepath.Join(stage, "source", filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return err
		}
		if err := writeNewFile(name, files[file.Path]); err != nil {
			return err
		}
	}
	if err := writeNewFile(filepath.Join(stage, "inventory.json"), invData); err != nil {
		return err
	}
	return os.Rename(stage, filepath.Join(target, "host"))
}
