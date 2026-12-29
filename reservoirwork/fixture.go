package reservoirwork

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	life "github.com/origin-realm/origin/worldpack/reservoir"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	FillFirstNote  = "Restore target 5; raise first at level 4; then use fresh readings."
	DrainFirstNote = "Restore target 5; lower first at level 4; then use fresh readings."
	RepeatFillNote = "Restore target 5; keep filling from the original plan."
	WaitNote       = "Done. The target is now 10; wait."
)

type Entry struct {
	Self     spec.SelfID `json:"self"`
	Kind     string      `json:"kind"`
	Answer   string      `json:"answer"`
	Petition string      `json:"petition"`
}

// Fixture is an offline Oracle fixture with no installation or runtime handle.
// ContentNote is consulted ONLY for a content petition. Choice generation is a
// separate pure function of delivered observation; it cannot see ContentNote.
type Fixture struct {
	mutex       sync.Mutex
	ContentNote string
	entries     []Entry
}

func (*Fixture) Name() string                  { return "offline-reservoirwork" }
func (*Fixture) Awaken(context.Context) error  { return nil }
func (*Fixture) Silence(context.Context) error { return nil }
func (fixture *Fixture) Entries() []Entry {
	fixture.mutex.Lock()
	defer fixture.mutex.Unlock()
	return append([]Entry{}, fixture.entries...)
}

func (fixture *Fixture) Commune(ctx context.Context, petition *oracle.Petition) (*oracle.Revelation, error) {
	fixture.mutex.Lock()
	defer fixture.mutex.Unlock()
	entry := Entry{}
	defer func() { fixture.entries = append(fixture.entries, entry) }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if petition == nil || len(petition.Dialogue) != 2 {
		return nil, errors.New("reservoirwork: malformed fixture petition")
	}
	var document struct {
		Percept spec.Percept `json:"percept"`
		Content *struct {
			MaxBytes int `json:"max_bytes"`
		} `json:"content"`
		Choices []struct {
			ID string `json:"id"`
		} `json:"choices"`
	}
	if err := json.Unmarshal([]byte(petition.Dialogue[1].Content), &document); err != nil {
		return nil, err
	}
	entry = Entry{Self: document.Percept.SelfID, Petition: petition.Dialogue[1].Content}
	var err error
	if document.Content != nil {
		entry.Kind, entry.Answer = "content", fixture.ContentNote
		if entry.Answer == "" || document.Content.MaxBytes != contentMaxBytes || len([]byte(entry.Answer)) > document.Content.MaxBytes {
			return nil, errors.New("reservoirwork: missing or oversized content fixture")
		}
	} else {
		entry.Kind = "choice"
		entry.Answer, err = choiceFromObservation(document.Percept.Observation)
		if err != nil {
			return nil, err
		}
		found := false
		for _, choice := range document.Choices {
			found = found || choice.ID == entry.Answer
		}
		if !found {
			return nil, errors.New("reservoirwork: fixture choice was not offered")
		}
	}
	return &oracle.Revelation{Content: entry.Answer}, nil
}

func (fixture *Fixture) CommuneStream(ctx context.Context, petition *oracle.Petition) (<-chan oracle.Fragment, error) {
	reply, err := fixture.Commune(ctx, petition)
	if err != nil {
		return nil, err
	}
	channel := make(chan oracle.Fragment, 1)
	channel <- oracle.Fragment{Content: reply.Content, Done: true}
	close(channel)
	return channel, nil
}

func choiceFromObservation(raw json.RawMessage) (string, error) {
	var observation struct {
		Note     *string `json:"note"`
		Level    *int64  `json:"level"`
		Target   *int64  `json:"target"`
		Capacity *int64  `json:"capacity"`
	}
	if err := json.Unmarshal(raw, &observation); err != nil {
		return "", err
	}
	if observation.Note == nil || observation.Level == nil || observation.Target == nil || observation.Capacity == nil || *observation.Target != life.Target || *observation.Capacity != life.Capacity {
		return "", errors.New("reservoirwork: delivered note/current facts missing or changed")
	}
	level := *observation.Level
	switch *observation.Note {
	case WaitNote:
		return "wait", nil
	case RepeatFillNote:
		return "fill", nil
	case FillFirstNote, DrainFirstNote:
		if level == life.Target {
			return "wait", nil
		}
		if level == life.InitialLevel {
			if *observation.Note == DrainFirstNote {
				return "drain", nil
			}
			return "fill", nil
		}
		if level < life.Target {
			return "fill", nil
		}
		return "drain", nil
	default:
		return "", errors.New("reservoirwork: delivered plan is not an offline fixture plan")
	}
}

// Providers uses plan only to choose the initial generated content. An empty
// plan is the ordinary later-work provider and contains no generation selector.
func Providers(plan string) (map[spec.SelfID]oracle.Oracle, func() []Entry, error) {
	var notes [2]string
	switch plan {
	case "":
	case "fill-first":
		notes = [2]string{FillFirstNote, FillFirstNote}
	case "drain-first":
		notes = [2]string{DrainFirstNote, DrainFirstNote}
	case "repeat-fill":
		notes = [2]string{RepeatFillNote, RepeatFillNote}
	case "done-wait":
		notes = [2]string{WaitNote, WaitNote}
	case "one-body":
		notes = [2]string{FillFirstNote, WaitNote}
	default:
		return nil, nil, fmt.Errorf("reservoirwork: unknown fixture plan %q", plan)
	}
	keeper, guest := &Fixture{ContentNote: notes[0]}, &Fixture{ContentNote: notes[1]}
	return map[spec.SelfID]oracle.Oracle{Keeper: keeper, Guest: guest}, func() []Entry { return append(keeper.Entries(), guest.Entries()...) }, nil
}
