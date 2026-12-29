// Package cove is the public, read-only cut of the Blackstone Cove journal.
// This summary is not a work receipt. It contains no instructions, provider
// text, PIDs, prompts, paths, response identifiers or raw event payloads.
package cove

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	// File is the only filename Read opens. To use a legacy summary, copy
	// the original unchanged to this filename in the selected data directory;
	// leave the original file in place.
	File = "cove-summary.json"

	Source = "blackstone-cove-1858/v1"
)

type View struct {
	Source       string    `json:"source"`
	At           time.Time `json:"at"`
	Steps        uint64    `json:"steps"`
	Actions      uint64    `json:"actions"`
	Denied       uint64    `json:"denied"`
	Checked      uint64    `json:"checked"`
	Spent        int64     `json:"spent_nusd"`
	RecapCost    int64     `json:"recap_cost_nusd"`
	RecapTotal   int64     `json:"recap_total_nusd"`
	Held         int64     `json:"held_nusd"`
	Warning      bool      `json:"warning"`
	Stopped      bool      `json:"stopped"`
	ReplayFailed bool      `json:"replay_failed"`
	Offline      bool      `json:"offline"` // source of the most recent settled actions
	Recap        []Hour    `json:"recap"`   // latest complete ten-hour block
	Chao         *ChaoView `json:"chao,omitempty"`
}

// ChaoView publishes only settled facts, not the model's note or prompt.
type ChaoView struct {
	Step       uint64 `json:"step"`
	Depth      int    `json:"depth_mm"`
	Watching   bool   `json:"watching"`
	Brain      string `json:"brain,omitempty"`
	HaikuSpent int64  `json:"haiku_spent_nusd,omitempty"`
}

type Hour struct {
	Step    uint64 `json:"step"`
	Depth   int    `json:"depth_mm"`
	Chao    string `json:"chao"`
	Wei     string `json:"wei"`
	Offline int    `json:"offline"`
}

func action(value string) bool {
	switch value {
	case "cross", "denied", "wait", "mend", "":
		return true
	default:
		return false
	}
}

// Read only the fixed, bounded projection, never an arbitrary Markdown file.
// A missing or invalid summary is absent and does not block its caller.
func Read(dir string) *View {
	if dir == "" {
		return nil
	}
	f, err := os.Open(filepath.Join(dir, File))
	if err != nil {
		return nil
	}
	defer f.Close()
	const limit = 16 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	var v View
	if err != nil || len(data) > limit || json.Unmarshal(data, &v) != nil || v.Source != Source || v.At.IsZero() ||
		v.Steps > 2000001 || v.Actions > 2*v.Steps || v.Denied > v.Actions ||
		v.RecapCost < 0 || v.RecapTotal < v.RecapCost || v.Spent < v.RecapTotal ||
		v.Checked > v.Steps || v.Spent < 0 || v.Held < 0 || (v.ReplayFailed && !v.Stopped) {
		return nil
	}
	end := v.Steps - v.Steps%10
	if (end == 0 && len(v.Recap) != 0) || (end != 0 && len(v.Recap) != 10) {
		return nil
	}
	if c := v.Chao; c != nil && (c.Step == 0 || c.Step != v.Steps || c.Depth < 0 || c.Depth > 1000 ||
		c.HaikuSpent < 0 ||
		(c.Brain != "" && c.Brain != "connected" && c.Brain != "unavailable")) {
		return nil
	}
	for i, h := range v.Recap {
		if h.Step != end-9+uint64(i) || h.Depth < 0 || h.Depth > 1000 || h.Offline < 0 || h.Offline > 2 || !action(h.Chao) || !action(h.Wei) {
			return nil
		}
	}
	return &v
}
