package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/version"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const modulePath = "github.com/origin-realm/origin"

const metronAsset = "kosmos/aions/metron/aion.json"

const projectionReason = "Keep the module and Go directives for the selected production packages, which use no other modules."

var credits = map[string]string{
	"seshat/nearest/internal/crmath/": "seshat/nearest/internal/crmath/LICENSE",
	"world/earth/weather/dyn/":        "world/earth/weather/dyn/LICENSE.MITgcm",
}

// Together with the seven resident roots, these are the complete reviewed
// production package directories of the guarded resident inventory.
var guardedResidentDependencies = []string{
	"./aether",
	"./" + guardedBudgetPackage,
	"./nous/oracle",
	"./nous/resident",
	"./nous/resident/diagnostics",
	"./nous/resident/internal/recorded",
	"./nous/resident/reading",
	"./nous/resident/supervision",
}

func packageRoots(profile string) ([]string, error) {
	roots := []string{".", "./kernel", "./genesis", "./chronos", "./proto/spec"}
	switch profile {
	case "host":
		return roots, nil
	case "resident":
		return append(roots, "./installation", "./kosmos/aions/metron"), nil
	case "research":
		// model supplies the public data types used by grid.
		return append(roots, "./worldpack/pack", "./worldpack/timeline", "./world/earth/grid", "./world/earth/model"), nil
	default:
		return nil, fmt.Errorf("unknown profile %q; choose host, resident, or research", profile)
	}
}

// Use the recorded inventory generation, not today's producer defaults.
// An earlier resident archive still has its original production roots.
func (inv inventory) productionRoots() ([]string, error) {
	roots, err := packageRoots(inv.Profile)
	if err != nil {
		return nil, err
	}
	if inv.Format == inventoryFormat {
		return roots, nil
	}
	if inv.Format == guardedResidentFormat && inv.Profile == "resident" {
		return append(roots, guardedResidentDependencies...), nil
	}
	return nil, fmt.Errorf("invalid handoff inventory format %q for profile %q", inv.Format, inv.Profile)
}

func pack(root, profile, destination string) (pins, error) {
	target, err := newOutput(destination)
	if err != nil {
		return pins{}, err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return pins{}, err
	}
	if err := ordinaryDirectory(root); err != nil {
		return pins{}, err
	}
	contract, err := moduleContract(root)
	if err != nil {
		return pins{}, err
	}
	inv := inventory{
		Format: inventoryFormat, Profile: profile, Module: modulePath,
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		GoDirective: contract.goDirective, OriginalGoModSHA256: contract.sum, GoModProjection: projectionReason,
	}
	if profile == "resident" {
		inv.Format = guardedResidentFormat
	}
	paths, toolchain, err := sourcePaths(root, inv)
	if err != nil {
		return pins{}, err
	}
	current, err := readRegular(filepath.Join(root, "go.mod"), maxFileSize, true)
	if err != nil {
		return pins{}, err
	}
	if digest(current) != contract.sum {
		return pins{}, errors.New("source go.mod changed while selecting production dependencies")
	}
	inv.Toolchain = toolchain
	files := make(map[string][]byte, len(paths))
	var total int
	for _, name := range paths {
		var data []byte
		if name == "go.mod" {
			data = dependencyGoMod(contract.goDirective)
		} else {
			file := filepath.Join(root, filepath.FromSlash(name))
			data, err = readRegular(file, maxFileSize, true)
			if err != nil {
				return pins{}, fmt.Errorf("capture %s: %w", name, err)
			}
		}
		total += len(data)
		if total > maxArchiveSize || len(files) >= maxFiles {
			return pins{}, errors.New("source capture exceeds the handoff size limit")
		}
		inv.Files = append(inv.Files, fileRecord{name, fileMode, int64(len(data)), digest(data)})
		files[name] = data
	}
	if err := inv.validate(); err != nil {
		return pins{}, err
	}
	return writeArchive(target, inv, files)
}

type listedPackage struct {
	Dir, ImportPath, Name string
	Standard              bool
	Module                *struct {
		Path string
		Main bool
	}
	GoFiles, EmbedFiles                []string
	CgoFiles, CFiles, CXXFiles, MFiles []string
	HFiles, FFiles, SFiles, SysoFiles  []string
	SwigFiles, SwigCXXFiles            []string
}

func sourcePaths(root string, inv inventory) ([]string, string, error) {
	roots, err := inv.productionRoots()
	if err != nil {
		return nil, "", err
	}
	toolchain, err := localGo(root, "env", "GOVERSION")
	if err != nil {
		return nil, "", err
	}
	args := append([]string{"list", "-deps", "-json", "-mod=readonly", "-pgo=off"}, roots...)
	list, err := localGo(root, args...)
	if err != nil {
		return nil, "", err
	}
	files := map[string]bool{"go.mod": true, "LICENSE": true, "NOTICE.md": true}
	dec := json.NewDecoder(bytes.NewReader(list))
	for {
		var pkg listedPackage
		if err := dec.Decode(&pkg); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, "", fmt.Errorf("read Go production dependencies: %w", err)
		}
		if pkg.Standard {
			continue
		}
		if err := pkg.collect(root, inv, files); err != nil {
			return nil, "", err
		}
	}
	paths := make([]string, 0, len(files))
	for name := range files {
		paths = append(paths, name)
	}
	slices.Sort(paths)
	return paths, strings.TrimSpace(string(toolchain)), nil
}

func (pkg listedPackage) collect(root string, inv inventory, files map[string]bool) error {
	if pkg.Module == nil || !pkg.Module.Main || pkg.Module.Path != modulePath {
		return fmt.Errorf("production dependency %q is outside module %s", pkg.ImportPath, modulePath)
	}
	if pkg.Name == "main" {
		return fmt.Errorf("production dependency %q is not a library", pkg.ImportPath)
	}
	if len(pkg.CgoFiles)+len(pkg.CFiles)+len(pkg.CXXFiles)+len(pkg.MFiles)+len(pkg.HFiles)+len(pkg.FFiles)+
		len(pkg.SFiles)+len(pkg.SysoFiles)+len(pkg.SwigFiles)+len(pkg.SwigCXXFiles) != 0 {
		return fmt.Errorf("dependency %q has unsupported non-Go sources", pkg.ImportPath)
	}
	directory, err := filepath.Rel(root, pkg.Dir)
	if err != nil {
		return err
	}
	if !filepath.IsLocal(directory) {
		return fmt.Errorf("production dependency %q is outside the source root", pkg.ImportPath)
	}
	directory = filepath.ToSlash(directory)
	expected := modulePath
	if directory != "." {
		expected += "/" + directory
	}
	if expected != pkg.ImportPath {
		return fmt.Errorf("dependency %q is outside its module path", pkg.ImportPath)
	}
	for _, name := range pkg.GoFiles {
		if !strings.HasSuffix(name, ".go") || strings.ContainsAny(name, "/\\") {
			return fmt.Errorf("unexpected Go source %q in %s", name, pkg.ImportPath)
		}
		if directory != "." {
			name = directory + "/" + name
		}
		if !inv.allowsSource(name) {
			return fmt.Errorf("Go source %q is outside the handoff profile", name)
		}
		files[name] = true
		for prefix, notice := range credits {
			if strings.HasPrefix(name, prefix) {
				files[notice] = true
			}
		}
	}
	for _, name := range pkg.EmbedFiles {
		if directory != "." {
			name = directory + "/" + name
		}
		if inv.Profile != "resident" || name != metronAsset {
			return fmt.Errorf("embedded file %q is not a reviewed handoff asset", name)
		}
		files[name] = true
	}
	return nil
}

type sourceModule struct {
	goDirective string
	sum         string
}

func dependencyGoMod(goDirective string) []byte {
	return []byte("module " + modulePath + "\n\ngo " + goDirective + "\n")
}

func validGoDirective(goDirective string) bool {
	return !strings.ContainsAny(goDirective, "- \t\r\n") && version.Compare("go"+goDirective, "go1.23") >= 0
}

func moduleContract(root string) (sourceModule, error) {
	original, err := readRegular(filepath.Join(root, "go.mod"), maxFileSize, true)
	if err != nil {
		return sourceModule{}, err
	}
	data, err := localGo(root, "mod", "edit", "-json", "go.mod")
	if err != nil {
		return sourceModule{}, err
	}
	var mod struct {
		Module           struct{ Path string }
		Go               string
		Replace, Exclude []json.RawMessage
	}
	if err := json.Unmarshal(data, &mod); err != nil {
		return sourceModule{}, fmt.Errorf("read go.mod: %w", err)
	}
	if mod.Module.Path != modulePath || !validGoDirective(mod.Go) {
		return sourceModule{}, fmt.Errorf("pack requires the %s module root with a Go 1.23 or newer directive", modulePath)
	}
	if len(mod.Replace) != 0 || len(mod.Exclude) != 0 {
		return sourceModule{}, errors.New("source go.mod must not contain module replacements or exclusions")
	}
	return sourceModule{goDirective: mod.Go, sum: digest(original)}, nil
}

func localGo(root string, args ...string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	for _, variable := range os.Environ() {
		key, _, _ := strings.Cut(variable, "=")
		key = strings.ToUpper(key)
		if (!strings.HasPrefix(key, "GO") || key == "GOCACHE" || key == "GOMODCACHE" || key == "GOPATH") && key != "CGO_ENABLED" {
			cmd.Env = append(cmd.Env, variable)
		}
	}
	cmd.Env = append(cmd.Env, "GOENV=off", "GO111MODULE=on", "GOTOOLCHAIN=local", "GOWORK=off",
		"GOPROXY=off", "GOSUMDB=off", "GONOPROXY=none", "GOVCS=*:off", "GOFLAGS=-p=1",
		"CGO_ENABLED=0", "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)
	data, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil, fmt.Errorf("go %s: %s", strings.Join(args, " "), bytes.TrimSpace(exit.Stderr))
	}
	return data, err
}
