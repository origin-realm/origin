package entry

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
)

const (
	humanSeatCapacity     = 32
	humanSeatReplace      = 0x1 // MOVEFILE_REPLACE_EXISTING
	humanSeatWriteThrough = 0x8 // MOVEFILE_WRITE_THROUGH
)

type humanSeat struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s humanSeat) actor() oh.Actor {
	return oh.Actor{Name: s.Name + " · " + s.ID[:16], Family: "human"}
}

func (s humanSeat) view() Row {
	return Row{"id": s.ID, "name": s.Name, "signature": s.actor().Name}
}

type humanSeatState struct {
	Binding string      `json:"binding"`
	Seats   []humanSeat `json:"seats"`
	Last    string      `json:"lastSeat,omitempty"`
	Task    string      `json:"lastTask,omitempty"`
}

func (s humanSeatState) seat(id string) (humanSeat, bool) {
	for _, seat := range s.Seats {
		if seat.ID == id {
			return seat, true
		}
	}
	return humanSeat{}, false
}

// Derive the local UI file from the OS user, the actual volume identity and its
// first record. The file deliberately contains no data from the material archive.
func (l *localResidence) humanSeatFile(physical string, snapshot oh.Snapshot) (string, string, error) {
	account, err := user.Current()
	if err != nil || account.Uid == "" || len(snapshot.Log) == 0 || physical == "" {
		return "", "", humanSeatUnavailable
	}
	binding := string(oh.Digest([]string{"human-seat-v1", account.Uid, physical, string(snapshot.Log[0].Ref)}))
	dir := l.humanSeatDir
	if dir == "" {
		config, err := os.UserConfigDir()
		if err != nil || !filepath.IsAbs(config) || !filepath.IsAbs(account.HomeDir) || !withinResidence(account.HomeDir, config) {
			return "", "", problem{"human-seat-profile", "Signing identity memory must be stored in the current system account's local user directory; current configuration is unavailable.", "The original book is unchanged; restore the local user configuration before opening the signing identity again."}
		}
		dir = filepath.Join(config, "ORIGIN", "human-seats")
	}
	target, err := residenceTarget(dir)
	if relative, relErr := filepath.Rel(dir, target); err != nil || relErr != nil || relative != "." {
		return "", "", humanSeatUnavailable
	}
	for _, other := range append(append([]string(nil), l.protected...), l.dir) {
		other, err := residenceTarget(other)
		if err != nil || withinResidence(other, dir) || withinResidence(dir, other) {
			return "", "", humanSeatUnavailable
		}
	}
	return filepath.Join(dir, binding+".json"), binding, nil
}

func readHumanSeatState(path, binding string) (humanSeatState, error) {
	state := humanSeatState{Binding: binding, Seats: []humanSeat{}}
	closer, err := pinHumanSeatStateDirectory(filepath.Dir(path), false)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, humanSeatUnavailable
	}
	defer closer()
	entry, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil || !entry.Mode().IsRegular() || entry.Size() > 16<<10 {
		return state, humanSeatUnavailable
	}
	file, err := os.Open(path)
	if err != nil {
		return state, humanSeatUnavailable
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !os.SameFile(entry, info) {
		return state, humanSeatUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(file, (16<<10)+1))
	if err != nil || len(raw) > 16<<10 || object(raw) != nil || strict(raw, &state) != nil || state.Binding != binding || len(state.Seats) > humanSeatCapacity {
		return humanSeatState{}, humanSeatUnavailable
	}
	seen := make(map[string]bool, len(state.Seats)*2)
	for _, seat := range state.Seats {
		if !humanSeatID(seat.ID) || !humanSeatName(seat.Name) || seen[seat.ID[:16]] || seen[strings.ToLower(seat.Name)] {
			return humanSeatState{}, humanSeatUnavailable
		}
		seen[seat.ID[:16]], seen[strings.ToLower(seat.Name)] = true, true
	}
	if _, ok := state.seat(state.Last); state.Last != "" && !ok || state.Task != "" && (!ok || !valid(state.Task)) {
		return humanSeatState{}, humanSeatUnavailable
	}
	return state, nil
}

func writeHumanSeatState(path string, state humanSeatState) error {
	dir := filepath.Dir(path)
	closer, err := pinHumanSeatStateDirectory(dir, true)
	if err != nil {
		return humanSeatUnavailable
	}
	defer closer()
	file, err := os.CreateTemp(dir, ".seat-*")
	if err != nil {
		return humanSeatUnavailable
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(state)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err != nil || closeErr != nil || moveHumanSeatFile(file.Name(), path, humanSeatReplace|humanSeatWriteThrough) != nil {
		return humanSeatUnavailable
	}
	return nil
}
