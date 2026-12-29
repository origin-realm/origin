package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	recapName      = "ignite-recap.md"
	statusNoteName = "ignite-status.md"
	statusName     = "ignite-status.json"
)

type hourView struct {
	Step      uint64 `json:"hour"`
	Depth     int    `json:"tide_mm"`
	Walker    string `json:"walker"`
	NetKeeper string `json:"net_keeper"`
}

type walkerView struct {
	Step     uint64 `json:"hour"`
	Depth    int    `json:"tide_mm"`
	Watching bool   `json:"watching"`
}

type statusView struct {
	At           time.Time   `json:"at"`
	Steps        uint64      `json:"hours"`
	Actions      uint64      `json:"actions"`
	Denied       uint64      `json:"denied"`
	Checked      uint64      `json:"checked_hours"`
	Stopped      bool        `json:"stopped"`
	ReplayFailed bool        `json:"replay_failed"`
	Mode         string      `json:"mode"`
	Recap        []hourView  `json:"recap,omitempty"`
	Walker       *walkerView `json:"walker,omitempty"`
}

func readView(dir string) *statusView {
	raw, err := os.ReadFile(filepath.Join(dir, statusName))
	if err != nil {
		return nil
	}
	var view statusView
	if json.Unmarshal(raw, &view) != nil {
		return nil
	}
	return &view
}

func writeView(dir string, v statusView) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeLatest(filepath.Join(dir, statusName), data)
}

func (r *runner) publish(stopped, failed bool) error {
	j := r.book
	v := statusView{
		At: time.Now(), Steps: j.steps, Actions: j.actions, Denied: j.denied,
		Checked: j.checked, Stopped: stopped, ReplayFailed: failed, Mode: policyRules, Recap: j.recap.Hours,
	}
	if j.study != nil {
		v.Mode, v.Walker = policyMemory, j.study.view
	}
	// A custom gate may be interrupted between two ten-hour recaps.
	if len(v.Recap) > 0 && (r.recapWritten != v.Recap[len(v.Recap)-1].Step || (stopped && r.replayDue())) {
		note := renderRecap(j.recap)
		if failed {
			note = "Replay failed. This local record is not a verified result.\n\n" + note
		} else if r.replayDue() {
			note = "Replay interrupted; the next run will check this record first.\n\n" + note
		}
		if err := writeLatest(filepath.Join(r.dir, recapName), []byte(note)); err != nil {
			return err
		}
		r.recapWritten = v.Recap[len(v.Recap)-1].Step
	}
	state := "running"
	if stopped {
		state = "stopped"
	}
	if failed {
		state = "stopped: Replay failed"
	}
	mode := v.Mode
	var b strings.Builder
	fmt.Fprintf(&b, "# Blackstone Cove: %s\n\n", state)
	fmt.Fprintf(&b, "- %s | PID %d | updated %s | one world hour per %s\n", mode, os.Getpid(), v.At.Format("01-02 15:04:05 -07:00"), r.interval)
	fmt.Fprintf(&b, "- %d steps / %d world hours | walker and net keeper | %d actions, %d denied by the kernel\n", j.steps, j.steps, j.actions, j.denied)
	if j.checked > 0 {
		fmt.Fprintf(&b, "- Independent replay every %d steps. [Checked %d / %d hours](ignite-replay.json).\n", r.replayEvery, j.checked, j.steps)
	} else {
		fmt.Fprintf(&b, "- First independent replay at step %d.\n", r.replayEvery)
	}
	if failed {
		fmt.Fprintln(&b, "- [Replay failed](ignite-replay-failed.md). Resolve the discrepancy before resuming.")
	} else if r.replayDue() {
		fmt.Fprintln(&b, "- Replay interrupted; the next run will check the current boundary first.")
	}
	fmt.Fprintln(&b, "\n[Ten-hour recap](ignite-recap.md)")
	return errors.Join(writeView(r.dir, v), writeLatest(filepath.Join(r.dir, statusNoteName), []byte(b.String())))
}

func describe(name, action string) string {
	switch action {
	case "denied":
		return "**" + name + " was refused at the causeway**"
	case "cross":
		return name + " crossed the causeway"
	case "mend":
		return name + " mended a net"
	case "wait":
		return name + " waited in place"
	default:
		return name + " has no recorded action"
	}
}

func renderRecap(note recap) string {
	var b strings.Builder
	var actions, denied int
	for _, h := range note.Hours {
		for _, a := range []string{h.Walker, h.NetKeeper} {
			if a != "" {
				actions++
			}
			if a == "denied" {
				denied++
			}
		}
	}
	fmt.Fprint(&b, "# The last ten hours\n\n")
	first, last := note.Hours[0].Step, note.Hours[len(note.Hours)-1].Step
	fmt.Fprintf(&b, "Blackstone Cove, world hours %d-%d. %d offline actions; %d causeway refusals.\n\n", first, last, actions, denied)
	fmt.Fprint(&b, "World law: the causeway denies crossings above 200 mm.\n\n")
	if note.Said != nil {
		fmt.Fprintf(&b, "%s\n\n", note.Said.line())
	}
	fmt.Fprint(&b, "| World hour | Causeway depth | Resident actions |\n|---|---:|---|\n")
	for _, h := range note.Hours {
		end := firstHour.Add(time.Duration(h.Step) * time.Hour)
		fmt.Fprintf(&b, "| %d at %s | %d mm | %s; %s |\n", h.Step, end.Format("01-02 15:04"), h.Depth, describe("Walker", h.Walker), describe("Net keeper", h.NetKeeper))
	}
	return b.String()
}

func writeLatest(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".ignite-tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	// A concurrent file read can briefly deny replacement on Windows.
	for i := 0; ; i++ {
		err := os.Rename(file.Name(), path)
		if err == nil || runtime.GOOS != "windows" || i >= 10 {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
}
