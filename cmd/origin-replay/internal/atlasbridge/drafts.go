package atlasbridge

import (
	"fmt"

	world "github.com/origin-realm/origin/cmd/origin-replay/internal/atlas"
	"github.com/origin-realm/origin/proto/spec"
)

type commission struct {
	version     int
	origin, tip spec.EventID
}

func deskPrayer(digest spec.Hash) spec.PrayerID { return spec.PrayerID("atlas:desk:" + digest) }

func (l *Live) IngestDesk(event world.DeskEvent) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed != nil {
		return l.failed
	}
	if err := event.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrSourceConflict, err)
	}
	digest, err := spec.CanonicalDigest(event)
	if err != nil {
		return err
	}
	id := deskPrayer(digest)
	if _, exists := l.view.byPrayer[id]; exists {
		return nil
	}
	var parents []spec.EventID
	if prior := l.view.commissions[event.Job].tip; prior != "" {
		parents = append(parents, prior)
	}
	for _, attempt := range event.Attempts {
		if card := l.view.cards[attempt]; card.Job == event.Job && card.Return != "" {
			parents = append(parents, card.Return)
		}
	}
	_, err = l.apply(id, world.Input{Action: event.Action, Desk: &event}, parents...)
	return err
}

// Adoption returns only the decision for this exact acknowledgement key.
// A missing record is not a refusal or a reason to grant a local file write.
func (l *Live) Adoption(request spec.Hash) (Decision, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed != nil {
		return Decision{}, false, l.failed
	}
	row, ok := l.view.byPrayer[deskPrayer(request)]
	if !ok || row.Action != world.DraftAdopted {
		return Decision{}, false, nil
	}
	return row.Decision, true, nil
}

func (p *projection) foldCommission(row *Decision, event *world.DeskEvent) {
	current := p.commissions[event.Job]
	if row.Verdict == "granted" {
		current.tip = row.ID
		switch row.Action {
		case world.Commissioned:
			current.version, current.origin = 1, row.ID
		case world.DraftRedirected:
			p.commissions[event.Next] = commission{version: current.version + 1, origin: row.ID, tip: row.ID}
		}
		p.commissions[event.Job] = current
	}
	row.Version = current.version
}
