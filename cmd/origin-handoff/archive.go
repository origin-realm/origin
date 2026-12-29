package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/version"
	"io"
	"path"
	"slices"
	"strings"
)

const (
	inventoryFormat       = "origin-source-handoff/1"
	guardedResidentFormat = "origin-source-handoff/2"
	guardedBudgetPackage  = "installation/callbudget"

	inventoryName   = "host/inventory.json"
	sourcePrefix    = "host/source/"
	fileMode        = 0o644
	maxFiles        = 4096
	maxFileSize     = 16 << 20
	maxArchiveSize  = 64 << 20
)

var guardedBudgetSources = []string{
	guardedBudgetPackage + "/advance.go",
	guardedBudgetPackage + "/handoff.go",
	guardedBudgetPackage + "/ledger.go",
}

type pins struct{ archive, inventory string }

type fileRecord struct {
	Path   string `json:"path"`
	Mode   uint32 `json:"mode"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type inventory struct {
	Format              string       `json:"format"`
	Profile             string       `json:"profile"`
	Module              string       `json:"module"`
	GOOS                string       `json:"goos"`
	GOARCH              string       `json:"goarch"`
	Toolchain           string       `json:"toolchain"`
	GoDirective         string       `json:"go_directive"`
	OriginalGoModSHA256 string       `json:"original_go_mod_sha256"`
	GoModProjection     string       `json:"go_mod_projection"`
	Files               []fileRecord `json:"files"`
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func isPin(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func canonicalPin(value string) bool {
	return isPin(value) && value == strings.ToLower(value)
}

func (inv inventory) encoded() ([]byte, error) {
	data, err := json.Marshal(inv)
	return append(data, '\n'), err
}

func (inv inventory) validate() error {
	roots, err := inv.productionRoots()
	if err != nil {
		return err
	}
	if inv.Module != modulePath || !safeRelative(inv.GOOS) ||
		!safeRelative(inv.GOARCH) || strings.Contains(inv.GOOS+inv.GOARCH, "/") || !version.IsValid(inv.Toolchain) {
		return errors.New("invalid handoff inventory format or build profile")
	}
	if !validGoDirective(inv.GoDirective) || !canonicalPin(inv.OriginalGoModSHA256) || inv.GoModProjection != projectionReason {
		return errors.New("invalid handoff go.mod projection record")
	}
	if len(inv.Files) == 0 || len(inv.Files) > maxFiles {
		return errors.New("invalid handoff inventory file count")
	}
	paths := make(map[string]string)
	files := make(map[string]bool)
	packages := make(map[string]bool)
	var previous string
	for _, file := range inv.Files {
		if file.Path <= previous || !inv.allowsSource(file.Path) || file.Mode != fileMode ||
			file.Size < 0 || file.Size > maxFileSize || !canonicalPin(file.SHA256) {
			return fmt.Errorf("invalid inventory file record %q", file.Path)
		}
		previous = file.Path
		for name := file.Path; name != "."; name = path.Dir(name) {
			// Mark directories with a trailing slash to catch file/directory conflicts.
			entry := name
			if name != file.Path {
				entry += "/"
			}
			folded := strings.ToLower(name)
			if prior, present := paths[folded]; present && prior != entry {
				return fmt.Errorf("conflicting inventory path %q", name)
			}
			paths[folded] = entry
		}
		files[file.Path] = true
		if strings.HasSuffix(file.Path, ".go") {
			packages[path.Dir(file.Path)] = true
		}
	}
	required := []string{"go.mod", "LICENSE", "NOTICE.md"}
	if inv.Profile == "resident" {
		required = append(required, metronAsset)
	}
	if inv.Format == guardedResidentFormat {
		required = append(required, guardedBudgetSources...)
	}
	for _, name := range required {
		if !files[name] {
			return fmt.Errorf("inventory is missing %s", name)
		}
	}
	for _, root := range roots {
		if !packages[strings.TrimPrefix(root, "./")] {
			return fmt.Errorf("inventory is missing package %s", root)
		}
	}
	for prefix, notice := range credits {
		if packages[strings.TrimSuffix(prefix, "/")] != files[notice] {
			return fmt.Errorf("inventory does not match the production attribution for %s", prefix)
		}
	}
	return nil
}

func (inv inventory) allowsSource(name string) bool {
	if !safeRelative(name) {
		return false
	}
	switch name {
	case "go.mod", "LICENSE", "NOTICE.md":
		return true
	case metronAsset:
		return inv.Profile == "resident"
	}
	if inv.Format == guardedResidentFormat && path.Dir(name) == guardedBudgetPackage {
		return slices.Contains(guardedBudgetSources, name)
	}
	if inv.Format == guardedResidentFormat || inv.Profile == "research" {
		// For these profiles, the declared packages are the reviewed closure.
		roots, err := inv.productionRoots()
		directory := path.Dir(name)
		if err != nil || !slices.ContainsFunc(roots, func(root string) bool {
			return directory == strings.TrimPrefix(root, "./")
		}) {
			return false
		}
	}
	for _, notice := range credits {
		if name == notice {
			return true
		}
	}
	lower := strings.ToLower(name)
	if inv.Profile == "host" && (strings.HasPrefix(lower, "installation/") || strings.HasPrefix(lower, "kosmos/aions/metron/")) {
		return false
	}
	return strings.HasSuffix(name, ".go") && !strings.HasSuffix(lower, "_test.go")
}

func safeRelative(name string) bool {
	if len(name) > 512 {
		return false
	}
	for _, component := range strings.Split(name, "/") {
		if component == "" || component[0] == '.' || strings.HasSuffix(component, ".") || deviceName(component) {
			return false
		}
		switch strings.ToLower(component) {
		case "testdata", "vendor":
			return false
		}
		for _, ch := range []byte(component) {
			if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.ContainsRune("-_.", rune(ch))) {
				return false
			}
		}
	}
	return true
}

func deviceName(component string) bool {
	stem, _, _ := strings.Cut(component, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		switch stem[3:] {
		case "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
			return true
		}
	}
	return false
}

func writeArchive(target string, inv inventory, files map[string][]byte) (pins, error) {
	data, err := inv.encoded()
	if err != nil {
		return pins{}, err
	}
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	if err := writeMember(w, inventoryName, data); err != nil {
		return pins{}, err
	}
	for _, file := range inv.Files {
		if err := writeMember(w, sourcePrefix+file.Path, files[file.Path]); err != nil {
			return pins{}, err
		}
	}
	if err := w.Close(); err != nil {
		return pins{}, err
	}
	if archive.Len() > maxArchiveSize {
		return pins{}, errors.New("ZIP exceeds the handoff size limit")
	}
	if err := writeNewFile(target, archive.Bytes()); err != nil {
		return pins{}, err
	}
	return pins{digest(archive.Bytes()), digest(data)}, nil
}

func writeMember(w *zip.Writer, name string, data []byte) error {
	// DOS date 33 is January 1, 1980. No filesystem time or mode enters the ZIP.
	header := &zip.FileHeader{Name: name, Method: zip.Store, ModifiedDate: 33}
	header.SetMode(fileMode)
	member, err := w.CreateHeader(header)
	if err != nil {
		return err
	}
	_, err = member.Write(data)
	return err
}

func unpack(archive, destination string, expected pins) error {
	if !isPin(expected.archive) || !isPin(expected.inventory) {
		return errors.New("provide both independently retained SHA-256 pins as 64 hexadecimal digits")
	}
	target, err := newOutput(destination)
	if err != nil {
		return err
	}
	data, err := readRegular(archive, maxArchiveSize, false)
	if err != nil {
		return err
	}
	if digest(data) != strings.ToLower(expected.archive) {
		return errors.New("archive SHA-256 mismatch")
	}
	inv, invData, files, err := verifyArchive(data, strings.ToLower(expected.inventory))
	if err != nil {
		return err
	}
	return publishSource(target, inv, invData, files)
}

func verifyArchive(data []byte, inventoryPin string) (inventory, []byte, map[string][]byte, error) {
	var inv inventory
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return inv, nil, nil, fmt.Errorf("read handoff ZIP: %w", err)
	}
	if len(z.File) < 2 || len(z.File) > maxFiles+1 || z.Comment != "" {
		return inv, nil, nil, errors.New("invalid handoff ZIP directory")
	}
	members := make(map[string]*zip.File, len(z.File))
	for _, file := range z.File {
		name, isSource := strings.CutPrefix(file.Name, sourcePrefix)
		if file.Name != inventoryName && (!isSource || !safeRelative(name)) {
			return inv, nil, nil, fmt.Errorf("unsafe archive member %q", file.Name)
		}
		if members[file.Name] != nil {
			return inv, nil, nil, fmt.Errorf("duplicate archive member %q", file.Name)
		}
		if file.CreatorVersion>>8 != 3 || file.Mode() != fileMode || file.Method != zip.Store ||
			file.Flags&1 != 0 || len(file.Extra) != 0 || file.Comment != "" ||
			file.UncompressedSize64 > maxFileSize || file.CompressedSize64 != file.UncompressedSize64 {
			return inv, nil, nil, fmt.Errorf("invalid archive mode or size for %q", file.Name)
		}
		members[file.Name] = file
	}
	invData, err := readMember(members[inventoryName])
	if err != nil {
		return inv, nil, nil, err
	}
	if digest(invData) != inventoryPin {
		return inv, nil, nil, errors.New("inventory SHA-256 mismatch")
	}
	if err := json.Unmarshal(invData, &inv); err != nil {
		return inv, nil, nil, fmt.Errorf("read inventory: %w", err)
	}
	canonical, err := inv.encoded()
	if err != nil || !bytes.Equal(canonical, invData) {
		return inv, nil, nil, errors.New("handoff inventory is not canonical")
	}
	if err := inv.validate(); err != nil {
		return inv, nil, nil, err
	}
	if len(members) != len(inv.Files)+1 {
		return inv, nil, nil, errors.New("archive member count does not match inventory")
	}
	files := make(map[string][]byte, len(inv.Files))
	var total int64
	for _, file := range inv.Files {
		member := members[sourcePrefix+file.Path]
		total += file.Size
		if member == nil || member.UncompressedSize64 != uint64(file.Size) || total > int64(len(data)) {
			return inv, nil, nil, fmt.Errorf("archive path or size does not match inventory: %s", file.Path)
		}
		contents, err := readMember(member)
		if err != nil {
			return inv, nil, nil, err
		}
		if digest(contents) != file.SHA256 {
			return inv, nil, nil, fmt.Errorf("archive file SHA-256 mismatch: %s", file.Path)
		}
		files[file.Path] = contents
	}
	if !bytes.Equal(files["go.mod"], dependencyGoMod(inv.GoDirective)) {
		return inv, nil, nil, errors.New("archive go.mod does not match the dependency-only projection")
	}
	return inv, invData, files, nil
}

func readMember(file *zip.File) ([]byte, error) {
	if file == nil {
		return nil, errors.New("missing handoff inventory")
	}
	r, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, int64(file.UncompressedSize64)+1))
	if err != nil || uint64(len(data)) != file.UncompressedSize64 {
		return nil, fmt.Errorf("invalid ZIP contents for %q", file.Name)
	}
	return data, nil
}
