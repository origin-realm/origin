package localmodel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	kernel32       = syscall.NewLazyDLL("kernel32.dll")
	driveType      = kernel32.NewProc("GetDriveTypeW")
	queryDevice    = kernel32.NewProc("QueryDosDeviceW")
	volumeName     = kernel32.NewProc("GetVolumeNameForVolumeMountPointW")
	finalPathName  = kernel32.NewProc("GetFinalPathNameByHandleW")
	errExecutable  = errors.New("Select a readable, non-linked local llama-server.exe file")
	errWeights     = errors.New("Select a readable, non-linked local GGUF weights file")
	errCache       = errors.New("Cannot use the local model cache directory (must be a non-linked local directory)")
	errFingerprint = errors.New("Could not read the complete GGUF weights to determine model identity")
)

// A lexical path is not a security check. Each component must also be opened
// without following reparse points and held against deletion or replacement.
type pinnedPath struct {
	path   string
	drive  string
	volume string
	dos    string
	files  []syscall.Handle
}

func (p *pinnedPath) close() {
	for i := len(p.files) - 1; i >= 0; i-- {
		syscall.CloseHandle(p.files[i])
	}
}

func (p *pinnedPath) driveStillBound() bool {
	volume, ok := localVolume(p.drive)
	return ok && volume == p.volume
}

func (p *pinnedPath) nativePath() string {
	leaf := p.files[len(p.files)-1]
	var name [32768]uint16
	const volumeNameNT = 2
	n, _, _ := finalPathName.Call(uintptr(leaf), uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)), volumeNameNT)
	if n == 0 || n >= uintptr(len(name)) {
		return ""
	}
	return syscall.UTF16ToString(name[:n])
}

// ValidatePair accepts only the two explicit Windows file selections.
func ValidatePair(executable, weights string) error {
	pair, err := SelectPair(executable, weights)
	if err == nil {
		pair.Close()
	}
	return err
}

// Pair pins both explicitly selected files across a native confirmation step.
// The caller must Close a selection it does not Start.
type Pair struct {
	mu      sync.Mutex
	exe     *pinnedPath
	weights *pinnedPath
	name    string
}

// SelectPair opens the two selected files without following reparse points.
func SelectPair(executable, weights string) (*Pair, error) {
	exe, model, err := pinPair(executable, weights)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(weights)
	return &Pair{exe: exe, weights: model, name: strings.TrimSuffix(name, filepath.Ext(name))}, nil
}

func (p *Pair) take() (*pinnedPath, *pinnedPath) {
	p.mu.Lock()
	defer p.mu.Unlock()
	exe, weights := p.exe, p.weights
	p.exe, p.weights = nil, nil
	return exe, weights
}

// Close releases an unused selection. After Start it does not affect the
// service, which then owns these file pins.
func (p *Pair) Close() {
	exe, weights := p.take()
	if exe != nil {
		weights.close()
		exe.close()
	}
}

func pinPair(executable, weights string) (exe, model *pinnedPath, err error) {
	if !strings.EqualFold(filepath.Base(executable), "llama-server.exe") {
		return nil, nil, errExecutable
	}
	if !strings.EqualFold(filepath.Ext(weights), ".gguf") {
		return nil, nil, errWeights
	}
	exe, err = pinPath(executable, false, errExecutable)
	if err != nil {
		return nil, nil, err
	}
	model, err = pinPath(weights, false, errWeights)
	if err != nil {
		exe.close()
		return nil, nil, err
	}
	var signature [4]byte
	var n uint32
	leaf := model.files[len(model.files)-1]
	if syscall.ReadFile(leaf, signature[:], &n, nil) != nil || n != 4 || string(signature[:]) != "GGUF" {
		model.close()
		exe.close()
		return nil, nil, errWeights
	}
	return exe, model, nil
}

func drivePath(path string) (string, []string, bool) {
	path = strings.ReplaceAll(path, "/", `\`)
	if len(path) < 4 || !isDriveLetter(path[0]) || path[1:3] != `:\` {
		return "", nil, false
	}
	pieces := strings.Split(path[3:], `\`)
	for _, part := range pieces {
		if part == "" || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") ||
			strings.ContainsAny(part, `<>:"|?*`) || strings.IndexFunc(part, func(r rune) bool { return r < 32 }) >= 0 {
			return "", nil, false
		}
		basis, _, _ := strings.Cut(part, ".")
		switch strings.ToUpper(strings.TrimRight(basis, " ")) {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$",
			"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "COM¹", "COM²", "COM³",
			"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9", "LPT¹", "LPT²", "LPT³":
			return "", nil, false
		}
	}
	return strings.ToUpper(path[:2]), pieces, true
}

func isDriveLetter(ch byte) bool {
	return ('a' <= ch && ch <= 'z') || ('A' <= ch && ch <= 'Z')
}

// Resolve the actual volume for path pins and for all child I/O except loading
// the PE image, which needs a drive-letter path for side-by-side activation.
func localVolume(drive string) (string, bool) {
	root, _ := syscall.UTF16PtrFromString(drive + `\`)
	drivePtr, _ := syscall.UTF16PtrFromString(drive)
	kind, _, _ := driveType.Call(uintptr(unsafe.Pointer(root)))
	if kind != 2 && kind != 3 { // DRIVE_REMOVABLE, DRIVE_FIXED
		return "", false
	}
	var target [1024]uint16
	size, _, _ := queryDevice.Call(uintptr(unsafe.Pointer(drivePtr)), uintptr(unsafe.Pointer(&target[0])), uintptr(len(target)))
	if size == 0 || !strings.HasPrefix(syscall.UTF16ToString(target[:]), `\Device\HarddiskVolume`) {
		return "", false
	}
	var volume [64]uint16
	ok, _, _ := volumeName.Call(uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&volume[0])), uintptr(len(volume)))
	name := syscall.UTF16ToString(volume[:])
	return name, ok != 0 && strings.HasPrefix(name, `\\?\Volume{`) && strings.HasSuffix(name, `}\`)
}

func pinPath(path string, directory bool, refused error) (*pinnedPath, error) {
	drive, pieces, ok := drivePath(path)
	if !ok {
		return nil, refused
	}
	volume, ok := localVolume(drive)
	if !ok {
		return nil, refused
	}
	pin := &pinnedPath{
		path: strings.TrimSuffix(volume, `\`), drive: drive, volume: volume,
		dos: `\\?\` + drive + `\` + strings.Join(pieces, `\`),
	}
	for i, part := range pieces {
		pin.path += `\` + part
		ptr, err := syscall.UTF16PtrFromString(pin.path)
		if err != nil {
			pin.close()
			return nil, refused
		}
		ancestor := i != len(pieces)-1
		isDir := directory || ancestor
		share := uint32(syscall.FILE_SHARE_READ)
		if ancestor {
			// Renaming an unrelated sibling needs write access to its parent.
			// Still deny delete sharing so no pinned path component can move.
			share |= syscall.FILE_SHARE_WRITE
		}
		file, err := syscall.CreateFile(ptr, syscall.GENERIC_READ, share, nil,
			syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			pin.close()
			return nil, refused
		}
		pin.files = append(pin.files, file)
		var info syscall.ByHandleFileInformation
		if syscall.GetFileInformationByHandle(file, &info) != nil ||
			info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
			(info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != isDir {
			pin.close()
			return nil, refused
		}
	}
	return pin, nil
}

func weightAlias(ctx context.Context, name string, model *pinnedPath) (string, error) {
	// Hash the already selected file handle, never a fresh path lookup.
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		return "", errFingerprint
	}
	var handle syscall.Handle
	leaf := model.files[len(model.files)-1]
	err = syscall.DuplicateHandle(process, leaf, process, &handle, 0, false, syscall.DUPLICATE_SAME_ACCESS)
	if err != nil {
		return "", errFingerprint
	}
	file := os.NewFile(uintptr(handle), "GGUF")
	defer file.Close()
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", errFingerprint
	}
	hash := sha256.New()
	buf := make([]byte, 1<<20)
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, err := file.Read(buf)
		hash.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", errFingerprint
		}
	}
	if !modelName.MatchString(name) {
		name = "local"
	}
	if len(name) > 43 {
		name = name[:43]
	}
	return name + "-" + hex.EncodeToString(hash.Sum(nil)[:10]), nil
}
