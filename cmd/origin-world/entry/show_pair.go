package entry

import (
	"encoding/json"
	"path/filepath"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

var pairedShowSelectors = bad("A paired view at the same step accepts only at and keys; it does not accept where, level, from, or to.")

func (r Request) validatePairedShow() error {
	if !valid(r.History) || !valid(r.Other) || r.History == r.Other {
		return bad("A paired view at the same step requires explicit selection of two different histories: history must be the direct parent, and other the only direct child.")
	}
	if r.At == nil || r.Keys == "" {
		return bad("A paired view at the same step requires explicit at and non-empty keys.")
	}
	if r.Where != "" || r.Level != "" || r.From != nil || r.To != nil {
		return pairedShowSelectors
	}
	return nil
}

func (e Engine) showPair(parentDir string, w pack.World, r Request, emit Emit) error {
	quantities, err := answerKeys(w, r.Keys)
	if err != nil {
		return err
	}
	if err := cleanPath(e.Root, w.ID, r.Other); err != nil {
		return err
	}
	pair, err := e.session(w).VerifyDirectPair(filepath.Join(filepath.Dir(parentDir), r.Other), r.History, *r.At)
	if err != nil {
		return bad("Cannot verify a common reading for these native direct parent/child histories at the selected step; select a step between the cut point and their shared ledger head.")
	}

	// The verified snapshots have already been captured and their locks
	// released. Project each once rather than re-opening either history.
	parent, err := pairedPoint(w, pair.Parent, quantities)
	if err != nil {
		return err
	}
	child, err := pairedPoint(w, pair.Child, quantities)
	if err != nil {
		return err
	}
	return emit(Row{
		"type": "paired-view", "verified": true,
		"other": r.Other, "step": *r.At, "cut": pair.ForkAt, "parent_digest": pair.ForkDigest,
		"parent": parent, "child": child,
	})
}

func pairedPoint(w pack.World, point timeline.PairPoint, quantities []pack.Quantity) (Row, error) {
	view, err := answerState(w, point.State)
	if err != nil {
		return nil, bad("Cannot read the public view at the selected step.")
	}
	state := make(Row, len(quantities)+1)
	for _, quantity := range quantities {
		state[quantity.Key] = scalar(view[quantity.Key])
	}
	if scene, ok := pairedPublicScene(view["atlas_scene"]); ok {
		state["atlas_scene"] = scene
	}
	return Row{"head": point.Head, "digest": point.Digest, "state": state}, nil
}

// Re-project the public scene rather than copying an arbitrary view field.
// A pack may supply either the Go scene type or its JSON object shape.
func pairedPublicScene(value any) (pack.PerspectiveScene, bool) {
	var view map[string]any
	var scene pack.PerspectiveScene
	if value == nil {
		return scene, false
	}
	raw, err := json.Marshal(value)
	if err != nil || json.Unmarshal(raw, &view) != nil {
		return scene, false
	}
	line, ok := pairedSceneString(view["line"], 120)
	if !ok {
		return scene, false
	}
	scene.Line = line
	entries, hasOffers := view["offers"]
	if !hasOffers {
		return scene, true
	}
	offers, ok := entries.([]any)
	if !ok || len(offers) > 3 {
		return scene, false
	}
	for _, entry := range offers {
		fields, _ := entry.(map[string]any)
		label, labelOK := pairedSceneString(fields["label"], 36)
		key, keyOK := pairedSceneString(fields["control"], 200)
		value := fields["value"]
		_, boolean := value.(bool)
		_, stringValue := pairedSceneString(value, 200)
		if !labelOK || !keyOK || (!boolean && !stringValue) {
			return scene, false
		}
		scene.Offers = append(scene.Offers, pack.PerspectiveOffer{Label: label, Control: key, Value: value})
	}
	return scene, true
}

func pairedSceneString(value any, limit int) (string, bool) {
	text, ok := value.(string)
	return text, ok && len(text) <= utf8.UTFMax*limit && utf8.RuneCountInString(text) <= limit
}
