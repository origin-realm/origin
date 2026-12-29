// resident-composition builds a local workspace for compiled resident offers.
package main

import (
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	hostModule = "github.com/origin-realm/origin"
	authorA    = "local.example/residents/field-notebook"
	authorB    = "local.example/residents/intervention-lab"
	operator   = "local.example/residents/operator"
)

//go:embed templates/*.go.txt
var sources embed.FS

type authorPlan struct {
	Instance        string `json:"instance"`
	RunID           string `json:"run_id"`
	World           string `json:"world"`
	ResidentProfile string `json:"resident_profile"`
	DeviceProfile   string `json:"device_profile"`
	PhaseLimit      int    `json:"phase_limit"`
}

func main() {
	source := flag.String("source", ".", "local ORIGIN source root")
	destination := flag.String("destination", "", "new workspace outside the ORIGIN source root")
	guarded := flag.Bool("guarded", false, "include the optional static METRON call-budget handoff commands")
	flag.Parse()
	if flag.NArg() != 0 || *destination == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := generate(*source, *destination, *guarded); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate(source, destination string, guarded bool) error {
	source, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	source, err = filepath.EvalSymlinks(source)
	if err != nil {
		return err
	}
	module, err := os.ReadFile(filepath.Join(source, "go.mod"))
	if err != nil {
		return fmt.Errorf("read ORIGIN module: %w", err)
	}
	words := strings.Fields(string(module))
	if len(words) < 2 || words[0] != "module" || words[1] != hostModule {
		return errors.New("source does not name the ORIGIN module root")
	}
	if _, err := os.Stat(filepath.Join(source, "installation", "planned.go")); err != nil {
		return fmt.Errorf("source does not contain the resident installation package: %w", err)
	}
	if guarded {
		for _, name := range []string{"advance.go", "handoff.go", "ledger.go"} {
			path := filepath.Join(source, "installation", "callbudget", name)
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("guarded generation requires the local installation/callbudget source (%s is missing or not a regular file)", name)
			}
		}
	}
	destination, err = filepath.Abs(destination)
	if err != nil {
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(destination))
	if err != nil {
		return fmt.Errorf("resolve destination parent: %w", err)
	}
	destination = filepath.Join(parent, filepath.Base(destination))
	if relative, err := filepath.Rel(source, destination); err == nil &&
		relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return errors.New("destination must be outside the ORIGIN source root")
	}
	if err := os.Mkdir(destination, 0700); err != nil {
		return fmt.Errorf("reserve new destination: %w", err)
	}
	for _, name := range []string{"author-a", "author-b", "operator", "operator/plans", "cache"} {
		if err := os.Mkdir(filepath.Join(destination, name), 0700); err != nil {
			return err
		}
	}

	for _, author := range []struct {
		directory string
		module    string
	}{{"author-a", authorA}, {"author-b", authorB}} {
		replacement := sourceReplacement(filepath.Join(destination, author.directory), source)
		body := fmt.Sprintf("module %s\n\ngo 1.23\n\nrequire %s v0.0.0\n\nreplace %s => %s\n", author.module, hostModule, hostModule, replacement)
		if err := os.WriteFile(filepath.Join(destination, author.directory, "go.mod"), []byte(body), 0600); err != nil {
			return err
		}
		if err := writeSource(destination, author.directory, "offer.go", author.directory); err != nil {
			return err
		}
	}

	body := fmt.Sprintf("module %s\n\ngo 1.23\n\nrequire (\n\t%s v0.0.0\n\t%s v0.0.0\n\t%s v0.0.0\n)\n\nreplace (\n\t%s => %s\n\t%s => ../author-a\n\t%s => ../author-b\n)\n",
		operator, hostModule, authorA, authorB, hostModule,
		sourceReplacement(filepath.Join(destination, "operator"), source), authorA, authorB)
	if err := os.WriteFile(filepath.Join(destination, "operator", "go.mod"), []byte(body), 0600); err != nil {
		return err
	}
	if err := writeSource(destination, "operator", "main.go", "operator"); err != nil {
		return err
	}
	if guarded {
		if err := writeSource(destination, "operator", "guard.go", "operator-guard"); err != nil {
			return err
		}
	}
	if err := writePlans(destination); err != nil {
		return err
	}
	fmt.Printf("Workspace: %s\nOperator module: %s\nEmpty module cache: %s\n", destination, filepath.Join(destination, "operator"), filepath.Join(destination, "cache"))
	return nil
}

// sourceReplacement is relative to its own module so a workspace can move
// with its source tree. Different volumes require an absolute local path.
func sourceReplacement(moduleDir, source string) string {
	relative, err := filepath.Rel(moduleDir, source)
	if err != nil {
		return strconv.Quote(filepath.ToSlash(source))
	}
	relative = filepath.ToSlash(relative)
	if !strings.HasPrefix(relative, "../") && relative != ".." {
		relative = "./" + relative
	}
	return strconv.Quote(relative)
}

func writeSource(destination, directory, name, template string) error {
	raw, err := sources.ReadFile("templates/" + template + ".go.txt")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(destination, directory, name), raw, 0600)
}

func writePlans(destination string) error {
	notebook := authorPlan{"notebook", "run.metron.field-notebook", "metron/first-measure", "metron/static", "field-notebook/offline", 7}
	assay := authorPlan{"assay", "run.metron.intervention-lab", "metron/first-measure", "metron/static", "intervention-lab/offline", 7}
	uncompiled := assay
	uncompiled.DeviceProfile = "not-compiled/offline"
	for _, example := range []struct {
		name    string
		domains []authorPlan
	}{
		{"author-a", []authorPlan{notebook}},
		{"author-b", []authorPlan{assay}},
		{"combined", []authorPlan{notebook, assay}},
		{"uncompiled", []authorPlan{notebook, uncompiled}},
	} {
		raw, err := json.MarshalIndent(struct {
			Format  string       `json:"format"`
			Domains []authorPlan `json:"domains"`
		}{"origin-resident-installation/1", example.domains}, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(destination, "operator", "plans", example.name+".json"), append(raw, '\n'), 0600); err != nil {
			return err
		}
	}
	return nil
}
