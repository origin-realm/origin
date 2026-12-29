package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"

	cistern "github.com/origin-realm/origin/hosts/cistern"
)

// The view is an operator's finite, read-only snapshot. It never promises that
// the displayed prefix is the world's entire history.
const (
	viewMaxSources      = 128
	viewMaxReads        = 128
	viewMaxHTMLBytes    = 4 << 20
	viewMaxAionBytes    = 1 << 20
	viewMaxJournalBytes = 16 << 20
	viewPageSize        = 3
	viewPageCount       = 2
)

var errViewAionLimit = errors.New("view Aion exceeds 1 MiB")

// readBoundedViewAion reads only the captured extent of the opened regular
// file, and refuses a changed extent or a file beyond the supplied limit.
func readBoundedViewAion(path string, limit int64) (data []byte, err error) {
	return readBoundedViewAionWithOpen(path, limit, os.Open)
}

func readBoundedViewAionWithOpen(path string, limit int64, open func(string) (*os.File, error)) (data []byte, err error) {
	if path == "" || limit <= 0 || limit > viewMaxAionBytes {
		return nil, errors.New("view requires a bounded local Aion file")
	}
	// Reject a static special file before an open that could otherwise block.
	// This does not prevent a non-cooperative path replacement before open.
	before, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New("view Aion must be a regular file")
	}
	file, err := open(path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < 0 {
		return nil, errors.New("view Aion must be a regular file")
	}
	if info.Size() > limit {
		return nil, errViewAionLimit
	}
	data = make([]byte, int(info.Size()))
	if _, err := io.ReadFull(file, data); err != nil {
		return nil, err
	}
	after, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if after.Size() > limit {
		return nil, errViewAionLimit
	}
	if after.Size() != info.Size() {
		return nil, errors.New("view Aion changed during read")
	}
	return data, nil
}

func summonBoundedView(path string) (*genesis.SummonedRealm, error) {
	data, err := readBoundedViewAion(path, viewMaxAionBytes)
	if err != nil {
		return nil, err
	}
	host, err := cistern.HostRegistry()
	if err != nil {
		return nil, err
	}
	return genesis.SummonRealm(data, host)
}

type viewSource struct {
	Anchor       string
	EventID      spec.EventID
	Position     spec.LedgerPosition
	EventKind    string
	EventMoment  spec.WorldMoment
	DenialWrites []string
}

type viewDelivery struct {
	Number   int
	Event    viewSource
	Moment   spec.WorldMoment
	Level    int64
	Capacity int64
	Sources  []viewSource
}

type viewPage struct {
	Number     int
	Deliveries []viewDelivery
}

type viewRead struct {
	Path   string
	Source viewSource
}

type viewDocument struct {
	Run       spec.RunID
	Scripture spec.Hash
	Pages     []viewPage
	Denial    viewSource
	Prayer    spec.PrayerID
	Verb      spec.VerbID
	Reason    string
	Law       spec.LawID
	Unchanged bool
	Reads     []viewRead
	Sources   []viewSource
}

// view uses the same verified runtime for the delivery page, the ordinary
// refusal projection and the exact source lookups. It never starts a provider.
func view(configuration options) (err error) {
	if !configuration.trustedOperator {
		return errors.New("view requires -trusted-operator: an attestation of local historical access, not authentication")
	}
	if configuration.journal == "" || configuration.event == "" || configuration.out == "" {
		return errors.New("view requires -journal, -event and a new -out file")
	}
	if _, statErr := os.Lstat(configuration.out); statErr == nil {
		return errors.New("view output already exists")
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	// Page mode selects the intact-journal reader, so a damaged tail is never
	// repaired by a read-only view.
	configuration.deliveryPage = true
	configuration.boundedView = true
	raised, fresh, _, err := replayVerified(configuration)
	if err != nil {
		if errors.Is(err, errViewAionLimit) {
			return errViewAionLimit
		}
		if errors.Is(err, chronos.ErrJournalReadLimit) {
			return errors.New("view journal exceeds 16 MiB")
		}
		// Verification diagnostics may contain raw world state. Match the
		// bounded observe page's refusal rather than publishing that data.
		return errors.New("view could not verify the closed world journal")
	}
	defer func() { err = errors.Join(err, raised.Release()) }()
	pages := make([]resident.DeliveryPage, 0, viewPageCount)
	cursor := resident.DeliveryCursor{}
	for len(pages) < viewPageCount {
		page, readErr := resident.ReadDeliveries(configuration.context, fresh, cistern.KeeperSelf,
			cursor, viewPageSize, maxObservePageBytes)
		if readErr != nil {
			return readErr
		}
		if len(page.Deliveries) == 0 {
			break
		}
		pages = append(pages, page)
		cursor = page.Next
	}
	history := fresh.History()
	if len(history) == 0 {
		return errors.New("view: verified history is unavailable")
	}
	denialID, err := resident.DenialEventFor(history, configuration.event)
	if err != nil {
		return err
	}
	why, err := fresh.WhyEvent(denialID)
	if err != nil {
		return err
	}
	refusal, err := resident.RefusalFor(why)
	if err != nil {
		return err
	}

	document, err := buildViewDocument(fresh, pages, refusal)
	if err != nil {
		return err
	}
	var rendered boundedViewBuffer
	if err := cisternViewTemplate.Execute(&rendered, document); err != nil {
		return err
	}
	// The ledger remains owned for all reads, and is released before any
	// destination is published. The destination itself is never overwritten.
	if err := raised.Release(); err != nil {
		return err
	}
	if err := publishView(configuration.out, rendered.Bytes()); err != nil {
		return err
	}
	confirmation := fmt.Sprintf("view saved: %s\n", configuration.out)
	written, reportErr := io.WriteString(configuration.report, confirmation)
	if reportErr == nil && written != len(confirmation) {
		reportErr = io.ErrShortWrite
	}
	if reportErr != nil {
		return fmt.Errorf("view was saved, but its confirmation could not be written: %w", reportErr)
	}
	return nil
}

// buildViewDocument resolves only event IDs already present in the caller's
// authorized deliveries or refusal. Each source exposes its ID and position;
// a denial-read writer also exposes its kind, time and matching written paths,
// never unrelated event payloads or other residents' percepts.
func buildViewDocument(runtime *kernel.Runtime, pages []resident.DeliveryPage, refusal resident.Refusal) (viewDocument, error) {
	result := viewDocument{Run: runtime.Run(), Scripture: runtime.Scripture()}
	if len(refusal.Reads) > viewMaxReads {
		return viewDocument{}, errors.New("view refusal exceeds the 128-read bound")
	}
	// The denial identifies a writer for each read. Only that writer's
	// recorded writes may be shown on its source card.
	readsByWriter := make(map[spec.EventID][]string)
	for _, read := range refusal.Reads {
		readsByWriter[read.Writer] = append(readsByWriter[read.Writer], read.Path)
	}
	byID := make(map[spec.EventID]viewSource)
	add := func(id spec.EventID) (viewSource, error) {
		if existing, ok := byID[id]; ok {
			return existing, nil
		}
		if id == "" || len(byID) >= viewMaxSources {
			return viewSource{}, errors.New("view source references are empty or exceed the 128-event bound")
		}
		found, err := runtime.ReadHistoryPage(kernel.HistoryPageRequest{After: id, Limit: 1})
		if err != nil {
			return viewSource{}, fmt.Errorf("view source %q is not in the verified history: %w", id, err)
		}
		if found.Anchor == nil || found.Anchor.Event.EventID != id {
			return viewSource{}, fmt.Errorf("view source %q did not resolve to its exact event", id)
		}
		source := viewSource{Anchor: fmt.Sprintf("source-%03d", len(byID)+1), EventID: id, Position: found.Anchor.Event.LedgerPosition}
		if reads, isWriter := readsByWriter[id]; isWriter {
			written := make(map[string]bool, len(found.Anchor.Wrote))
			for _, path := range found.Anchor.Wrote {
				written[path] = true
			}
			seen := make(map[string]bool, len(reads))
			for _, path := range reads {
				if !written[path] {
					return viewSource{}, fmt.Errorf("view denial read %q does not match its source event's writes", path)
				}
				if !seen[path] {
					source.DenialWrites = append(source.DenialWrites, path)
					seen[path] = true
				}
			}
			source.EventKind = found.Anchor.Event.Type
			source.EventMoment = found.Anchor.Event.WorldTime
		}
		byID[id] = source
		result.Sources = append(result.Sources, source)
		return source, nil
	}
	if len(pages) > viewPageCount {
		return viewDocument{}, errors.New("view contains more than two delivery pages")
	}
	number := 0
	for _, page := range pages {
		if len(page.Deliveries) > viewPageSize {
			return viewDocument{}, errors.New("view delivery page exceeds the three-item bound")
		}
		if len(page.Deliveries) == 0 {
			continue
		}
		shown := viewPage{Number: len(result.Pages) + 1}
		for _, delivery := range page.Deliveries {
			var observation struct {
				Level    *int64 `json:"level"`
				Capacity *int64 `json:"capacity"`
			}
			if err := json.Unmarshal(delivery.Percept.Observation, &observation); err != nil || observation.Level == nil || observation.Capacity == nil {
				return viewDocument{}, errors.New("view: recorded Cistern observation lacks integer level or capacity")
			}
			event, err := add(delivery.Percept.DeliveryEventID)
			if err != nil {
				return viewDocument{}, err
			}
			number++
			item := viewDelivery{Number: number, Event: event, Moment: delivery.Percept.WorldTime, Level: *observation.Level, Capacity: *observation.Capacity}
			for _, id := range delivery.Percept.SourceEvents {
				source, err := add(id)
				if err != nil {
					return viewDocument{}, err
				}
				item.Sources = append(item.Sources, source)
			}
			shown.Deliveries = append(shown.Deliveries, item)
		}
		result.Pages = append(result.Pages, shown)
	}
	denial, err := add(refusal.Event)
	if err != nil {
		return viewDocument{}, err
	}
	result.Denial, result.Prayer, result.Verb = denial, refusal.PrayerID, refusal.VerbID
	result.Reason, result.Law, result.Unchanged = refusal.ReasonClass, refusal.LawID, refusal.StateUnchanged
	for _, read := range refusal.Reads {
		source, err := add(read.Writer)
		if err != nil {
			return viewDocument{}, err
		}
		result.Reads = append(result.Reads, viewRead{Path: read.Path, Source: source})
	}
	return result, nil
}

// boundedViewBuffer refuses rather than constructing or publishing a partial
// view when escaped output would exceed the advertised byte budget.
type boundedViewBuffer struct{ data bytes.Buffer }

func (b *boundedViewBuffer) Write(p []byte) (int, error) {
	if len(p) > viewMaxHTMLBytes-b.data.Len() {
		return 0, errors.New("view output exceeds the 4 MiB bound")
	}
	return b.data.Write(p)
}

func (b *boundedViewBuffer) Bytes() []byte { return b.data.Bytes() }

// publishView prepares and syncs all bytes outside the destination, then uses
// a same-directory hard link as an exclusive publication. Existing files,
// directories and symlinks are not replaced; unsupported links are refused.
func publishView(path string, data []byte) (err error) {
	parent := filepath.Dir(path)
	temporary, err := os.CreateTemp(parent, ".cistern-view-*")
	if err != nil {
		return err
	}
	name := temporary.Name()
	defer func() { _ = os.Remove(name) }()
	written, writeErr := temporary.Write(data)
	if writeErr == nil && written != len(data) {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil {
		writeErr = temporary.Sync()
	}
	closeErr := temporary.Close()
	if writeErr != nil || closeErr != nil {
		return errors.Join(writeErr, closeErr)
	}
	if err := os.Link(name, path); err != nil {
		return fmt.Errorf("view could not publish a new output without replacement: %w", err)
	}
	return nil
}

var cisternViewTemplate = template.Must(template.New("cistern-view").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"/><meta name="viewport" content="width=device-width, initial-scale=1"/><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'"/><title>Cistern observation log</title><style>
:root{color-scheme:light;--ink:#172d3d;--blue:#267b9c;--muted:#627887;--edge:#d8e8eb}*{box-sizing:border-box}html{scroll-behavior:smooth}body{margin:0;background:#f2f7f7;color:var(--ink);font:15px/1.7 system-ui,"Microsoft YaHei",sans-serif}main{max-width:1050px;margin:auto;padding:36px 24px 70px}a{color:#176b8b;overflow-wrap:anywhere}a:focus-visible{outline:3px solid #59a7c2;outline-offset:3px}header{padding:15px 0 30px;border-bottom:1px solid var(--edge)}h1{font-size:clamp(32px,5vw,48px);margin:4px 0 8px;line-height:1.2}h2{margin:38px 0 12px}h3{margin:0 0 8px}.eyebrow{font-size:12px;letter-spacing:.12em;color:#44849b;font-weight:750}.note{color:var(--muted);max-width:800px}.pages{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:18px}.page,.denial,.source{background:#fff;border:1px solid var(--edge);border-radius:16px;padding:20px}.delivery{border-top:1px solid #e3edf0;padding:14px 0}.delivery:first-of-type{border-top:0}.value{font-size:25px;color:var(--blue);font-weight:750}.meta{font-size:12px;color:var(--muted)}code{overflow-wrap:anywhere;word-break:break-all;font-size:12px}.sources{padding-left:19px}.denial{border-color:#efd5c5;background:#fff9f5}.denial strong{color:#a65030}.source{margin:8px 0;scroll-margin-top:20px}.source:target{border-color:#4694b5;background:#f4fcff}.source p{margin:4px 0}.top{font-size:12px}.footer{color:var(--muted);font-size:12px;margin-top:32px}@media(max-width:700px){main{padding:20px 15px 50px}.pages{grid-template-columns:1fr}}
</style></head><body><main><header><p class="eyebrow">CISTERN · Local read-only view</p><h1>Cistern observation log</h1><p class="note">This page is generated by verifying and replaying the closed journal you selected. It shows at most the first six observations. Opening the page does not run residents, submit requests, or modify the journal.</p></header><h2 id="observations">Observations</h2><div class="pages">{{range .Pages}}<section class="page" data-kind="page" data-page="{{.Number}}"><h3>Page {{.Number}}</h3>{{range .Deliveries}}<article class="delivery" data-kind="delivery" data-event-id="{{.Event.EventID}}" data-level="{{.Level}}" data-moment="{{.Moment}}"><div class="meta">Observation {{.Number}} · World time {{.Moment}}</div><div class="value">{{.Level}} / {{.Capacity}}</div><p>Observation event: <a href="#{{.Event.Anchor}}" data-event-id="{{.Event.EventID}}"><code>{{.Event.EventID}}</code></a></p><p>Observation sources:</p><ul class="sources" data-role="sources">{{range .Sources}}<li><a href="#{{.Anchor}}" data-event-id="{{.EventID}}"><code>{{.EventID}}</code></a></li>{{else}}<li>The record lists no source events.</li>{{end}}</ul></article>{{end}}</section>{{else}}<p>This verified prefix contains no keeper observations.</p>{{end}}</div><h2>Requests and denials</h2><section class="denial"><p><strong>Recorded denial</strong> · World request <code>{{.Verb}}</code> · <code>{{.Prayer}}</code></p><p>Event: <a href="#{{.Denial.Anchor}}" data-event-id="{{.Denial.EventID}}"><code>{{.Denial.EventID}}</code></a></p><p>Law <code>{{.Law}}</code>; reason class <code>{{.Reason}}</code>. {{if .Unchanged}}The record shows that the state did not change.{{else}}The record does not establish that the state was unchanged.{{end}}</p><p>Fields read by the ruling, with their sources:</p><ul>{{range .Reads}}<li><code>{{.Path}}</code> ← <a href="#{{.Source.Anchor}}" data-event-id="{{.Source.EventID}}"><code>{{.Source.EventID}}</code></a></li>{{else}}<li>No field reads were recorded.</li>{{end}}</ul><p class="note">The ledger records the reason class and the law. It does not identify which condition failed or infer what the resident was thinking.</p></section><h2>Source events</h2><p class="note">Each position below points to an exact event in the verified history. Only events referenced by the observations or denial above are shown.</p>{{range .Sources}}<section class="source" id="{{.Anchor}}" data-kind="source" data-event-id="{{.EventID}}" data-position="{{.Position}}"{{if .DenialWrites}} data-writer="true" data-event-kind="{{.EventKind}}" data-event-moment="{{.EventMoment}}"{{end}}><h3>Ledger position {{.Position}}</h3><p><code>{{.EventID}}</code></p>{{if .DenialWrites}}<p>Event type <code>{{.EventKind}}</code> · World time {{.EventMoment}}</p><p>This event wrote the following fields read by the ruling:</p><ul>{{range .DenialWrites}}<li data-kind="denial-write" data-path="{{.}}"><code>{{.}}</code></li>{{end}}</ul>{{end}}<a class="top" href="#observations">Back to observations ↑</a></section>{{end}}<p class="footer">World run <code>{{.Run}}</code> · Scripture seal <code>{{.Scripture}}</code>. This page is a limited snapshot. To see more records, use the existing paged observation command.</p></main></body></html>`))
