package entry

import (
	"context"
	"crypto/sha256"
	"debug/pe"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

// Residences is the host's immutable table of explicitly mounted Oh volumes.
// No request value is interpreted as a filesystem path.
type Residences struct {
	mounts []residenceMount
	local  *localResidence
}

type residenceMount struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	dir   string
}

func MountResidences(ctx context.Context, specs []string) (Residences, error) {
	var mounted Residences
	labels := make(map[string]bool, len(specs))
	for i, spec := range specs {
		label, dir, pair := strings.Cut(spec, "=")
		label, dir = strings.TrimSpace(label), strings.TrimSpace(dir)
		if !pair || label == "" || residenceName(label) != label || dir == "" || labels[label] {
			return Residences{}, problem{"residence-config", fmt.Sprintf("Residence configuration %d is invalid.", i+1), "Provide a unique name=volume-directory pair; names must not include a path or command."}
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			return Residences{}, residenceMissing()
		}
		resolved, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return Residences{}, residenceMissing()
		}
		mount := residenceMount{fmt.Sprintf("%x", sha256.Sum256([]byte(label+"\x00"+resolved))), label, resolved}
		if _, _, err := mount.open(ctx); err != nil {
			return Residences{}, err
		}
		mounted.mounts = append(mounted.mounts, mount)
		labels[label] = true
	}
	return mounted, nil
}

// Identity lets the portable launcher detect an old native process with
// different mounts, without storing their paths in its ready file.
func (r Residences) Identity() string {
	if len(r.mounts) == 0 && r.local == nil {
		return ""
	}
	var ids strings.Builder
	for _, mount := range r.mounts {
		ids.WriteString(mount.ID)
	}
	if r.local != nil {
		ids.WriteString("local:")
		ids.WriteString(r.local.ID)
		if info := r.local.moveInOHInfo; info != nil {
			fmt.Fprintf(&ids, "oh:%d:%d", info.Size(), info.ModTime().UnixNano())
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(ids.String())))
}

// WithMoveIn checks the sidecar next to the native Windows executable before
// publishing any routes. It neither searches PATH nor starts the sidecar.
func (r Residences) WithMoveIn(installDir string) Residences {
	if r.local == nil || runtime.GOOS != "windows" || !filepath.IsAbs(installDir) {
		return r
	}
	path := filepath.Join(installDir, "oh.exe")
	if info := moveInExecutableInfo(path); info != nil {
		r.local.moveInOH = path
		r.local.moveInOHInfo = info
	}
	return r
}

func moveInExecutableInfo(path string) os.FileInfo {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil
	}
	image, err := pe.NewFile(f)
	if err != nil || image.OptionalHeader == nil || image.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 || image.Characteristics&pe.IMAGE_FILE_DLL != 0 {
		return nil
	}
	var machine uint16
	switch runtime.GOARCH {
	case "amd64":
		machine = pe.IMAGE_FILE_MACHINE_AMD64
	case "arm64":
		machine = pe.IMAGE_FILE_MACHINE_ARM64
	case "386":
		machine = pe.IMAGE_FILE_MACHINE_I386
	}
	if machine != 0 && image.Machine == machine {
		return opened
	}
	return nil
}

func (r Residences) MoveInEnabled() bool {
	if r.local == nil || r.local.moveInOHInfo == nil {
		return false
	}
	info, err := os.Lstat(r.local.moveInOH)
	return err == nil && info.Mode().IsRegular() && os.SameFile(info, r.local.moveInOHInfo) &&
		info.Size() == r.local.moveInOHInfo.Size() && info.ModTime().Equal(r.local.moveInOHInfo.ModTime())
}

func (r Residences) catalog(ctx context.Context) []Row {
	var result []Row
	for _, mount := range r.mounts {
		result = append(result, Row{"id": mount.ID, "label": displayResidenceName(mount.Label)})
	}
	if r.local != nil {
		state := "ready"
		_, _, empty, err := r.local.openLocal(ctx)
		switch {
		case err != nil:
			state = "unavailable"
		case empty:
			state = "empty"
		}
		mount := Row{"id": r.local.ID, "label": displayResidenceName(r.local.Label), "local": true, "state": state}
		if state != "unavailable" && r.MoveInEnabled() {
			mount["moveIn"] = true
		}
		result = append(result, mount)
	}
	return result
}

func residenceMissing() problem {
	return problem{"residence-missing", "Residence volume or its ledger is missing.", "Check the mount configuration on this machine; this does not create a new ledger."}
}

func (m residenceMount) checkLedgerFiles() error {
	stat, err := os.Lstat(m.dir)
	if err != nil || !stat.IsDir() {
		return residenceMissing()
	}
	cut, err := os.Lstat(filepath.Join(m.dir, "cut.json"))
	if errors.Is(err, os.ErrNotExist) {
		return residenceMissing()
	}
	if err != nil || !cut.Mode().IsRegular() || !localResidenceMaterials(m.dir) {
		return invalidResidence()
	}
	return nil
}

func (m residenceMount) open(ctx context.Context) (oh.Snapshot, string, error) {
	return m.openWith(ctx, residenceLedger(m.dir).Open)
}

func (m residenceMount) openWith(ctx context.Context, replay func() (oh.Snapshot, error)) (oh.Snapshot, string, error) {
	if err := m.checkLedgerFiles(); err != nil {
		return oh.Snapshot{}, "", err
	}
	snapshot, err := replay()
	if err != nil || snapshot.Digest == "" {
		// Open also supports writers starting from a new/uncommitted book.
		// That's not a verified snapshot and must not pass as an empty mount.
		return oh.Snapshot{}, "", invalidResidence()
	}
	boundary, err := resident.Check(ctx, m.dir, snapshot)
	if err != nil {
		return oh.Snapshot{}, "", invalidResidence()
	}
	return snapshot, boundary, nil
}

func residenceLedger(dir string) *oh.Ledger {
	ledger := oh.NewLedger(dir)
	if residenceNativeErr == nil {
		ledger = ledger.WithMaterialChecks(residenceNativeChecks)
	}
	return ledger
}

func invalidResidence() problem {
	return problem{"residence-invalid", "Residence ledger failed validation.", "Check the committed original ledger and materials on this machine; this will not repair or rewrite them."}
}

// Oh follows content-addressed materials while replaying. A mounted volume
// must keep those files inside the explicit directory, not behind a link.
func localResidenceMaterials(dir string) bool {
	path := filepath.Join(dir, "materials")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return true // a verified zero-entry journal does not need materials
	}
	if err != nil || !info.IsDir() {
		return false
	}
	files, err := os.ReadDir(path)
	if err != nil {
		return false
	}
	for _, file := range files {
		if residenceRef(file.Name()) && !file.Type().IsRegular() {
			return false
		}
	}
	return true
}

func (r Residences) snapshot(ctx context.Context, id string) (Row, error) {
	if l := r.local; l != nil && l.ID == id {
		snapshot, boundary, empty, err := l.openLocal(ctx)
		if err != nil {
			return nil, err
		}
		if empty {
			return Row{"v": 1, "ok": true, "type": "residence", "id": l.ID, "label": displayResidenceName(l.Label),
				"local": true, "empty": true, "rows": []Row{}, "log": []Row{}}, nil
		}
		view, err := l.view(ctx, snapshot, boundary, true)
		if err != nil {
			return nil, err
		}
		view["local"] = true
		r.markOrigins(snapshot, view["log"].([]Row))
		return view, nil
	}
	for _, mount := range r.mounts {
		if mount.ID != id {
			continue
		}
		snapshot, boundary, err := mount.open(ctx)
		if err != nil {
			return nil, err
		}
		return mount.view(ctx, snapshot, boundary, false)
	}
	return nil, problem{"residence-unknown", "No such residence.", "Choose one from the residence list for the same entry point."}
}

func (m residenceMount) view(ctx context.Context, snapshot oh.Snapshot, boundary string, local bool) (Row, error) {
	view := Row{"v": 1, "ok": true, "type": "residence", "id": m.ID, "label": displayResidenceName(m.Label),
		"digest": snapshot.Digest, "rows": residenceRows(snapshot.Rows(), local)}
	var materials map[int]Row
	if boundary != "" {
		var err error
		materials, err = residenceMaterials(ctx, m.dir, snapshot, local)
		if err != nil {
			return nil, invalidResidence()
		}
		view["residentBoundary"] = boundary
	}
	view["log"] = residenceLog(snapshot, materials, local)
	return view, nil
}
