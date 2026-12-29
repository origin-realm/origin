package installgen

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func buildCandidate(root, checkout string, source []byte) error {
	goRoot := runtime.GOROOT()
	if !filepath.IsAbs(goRoot) {
		return errors.New("could not locate the local Go toolchain")
	}
	goCommand := filepath.Join(goRoot, "bin", "go")
	if runtime.GOOS == "windows" {
		goCommand += ".exe"
	}
	buildCache, moduleCache, err := candidateCaches(checkout)
	if err != nil {
		return err
	}
	tempParent, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return err
	}
	if err := requireExternalDirectory(checkout, tempParent); err != nil {
		return err
	}
	scratch, err := os.MkdirTemp(tempParent, "installgen-verify-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)

	// Use the checked bytes, not a second read of the external candidate.
	copyPath := filepath.Join(scratch, "candidate.go")
	if err := os.WriteFile(copyPath, source, 0600); err != nil {
		return err
	}
	overlay := struct {
		Replace map[string]string
	}{Replace: map[string]string{filepath.Join(root, registry): copyPath}}
	contents, err := json.Marshal(overlay)
	if err != nil {
		return err
	}
	overlayPath := filepath.Join(scratch, "overlay.json")
	if err := os.WriteFile(overlayPath, contents, 0600); err != nil {
		return err
	}

	// -mod=readonly protects go.mod. A separate modfile keeps any Go sum
	// bookkeeping and locks out of the checkout too.
	for _, name := range []string{"go.mod", "go.sum"} {
		file, err := readVersion(filepath.Join(checkout, name))
		if name == "go.sum" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(scratch, name), file.contents, 0600); err != nil {
			return err
		}
	}
	cmd := exec.Command(goCommand, "build", "-mod=readonly", "-buildvcs=false",
		"-modfile="+filepath.Join(scratch, "go.mod"), "-overlay="+overlayPath,
		"-o", filepath.Join(scratch, "packs.a"), "./packs")
	cmd.Dir = filepath.Dir(root)
	cmd.Env = append(cmd.Environ(),
		"GOENV=off", "GOFLAGS=", "GO111MODULE=on", "GOWORK=off", "GOTOOLCHAIN=local", "GOROOT="+goRoot,
		"GOPROXY=off", "GONOPROXY=none", "GOSUMDB=off", "GOVCS=*:off",
		"CGO_ENABLED=0", "GOCACHEPROG=", "GOCACHE="+buildCache, "GOMODCACHE="+moduleCache,
		"GOPATH="+filepath.Join(scratch, "gopath"), "GOTMPDIR="+scratch,
		"TMPDIR="+scratch, "TEMP="+scratch, "TMP="+scratch,
		"GOTELEMETRYDIR="+filepath.Join(scratch, "telemetry"))
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("offline candidate build failed: %w\n%s", err, output)
	}
	return nil
}

func candidateCaches(checkout string) (buildCache, moduleCache string, err error) {
	buildCache = os.Getenv("GOCACHE")
	if buildCache == "" {
		cacheDir, err := os.UserCacheDir()
		if err != nil {
			return "", "", err
		}
		buildCache = filepath.Join(cacheDir, "go-build")
	}
	moduleCache = os.Getenv("GOMODCACHE")
	if moduleCache == "" {
		paths := filepath.SplitList(os.Getenv("GOPATH"))
		if len(paths) > 0 && paths[0] != "" {
			moduleCache = filepath.Join(paths[0], "pkg", "mod")
		} else {
			homeDir, err := os.UserHomeDir()
			if err != nil {
				return "", "", err
			}
			moduleCache = filepath.Join(homeDir, "go", "pkg", "mod")
		}
	}
	if err := requireExternalDirectory(checkout, buildCache); err != nil {
		return "", "", fmt.Errorf("GOCACHE: %w", err)
	}
	if err := requireExternalDirectory(checkout, moduleCache); err != nil {
		return "", "", fmt.Errorf("GOMODCACHE: %w", err)
	}
	return buildCache, moduleCache, nil
}
