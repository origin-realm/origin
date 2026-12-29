package main

// A host roster is one host's written claim about the implementations it
// installs. It is a document rather than a table of Go literals so that the
// gate can be pointed at a world this repository never compiled: the operator
// writes down what the machine actually carries, and the loader holds that
// claim to the same exact match it has always demanded.
//
// The roster is the host speaking, never the world. Nothing in this command
// builds a roster out of scripture, because a gate that reads its answer off
// the thing it is checking proves nothing at all.
//
// A roster is not protocol. It is the input shape of this checker, and it may
// change without a covenant version moving.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

// The document forms this gate reads. A roster written against any other form
// is refused rather than interpreted approximately, and the refusal names every
// form that would have been read.
//
// Version one installs implementations and nothing else. It is unchanged and
// stays readable, because a host that wrote one before this addition wrote a
// complete claim and must not be asked to rewrite it. Version two adds the
// books a host brought. The two are separate forms rather than one lenient
// form: a version-one document that mentions a book is a host writing a claim
// in a language it did not declare, and that is refused.
const (
	rosterFormat      = "origin-host-roster/1"
	rosterFormatBooks = "origin-host-roster/2"
)

func rosterFormsRead() string {
	return `"` + rosterFormat + `" and "` + rosterFormatBooks + `"`
}

// rosterDocument is version one, and is left exactly as it was. It carries no
// books field, so a book offered under version one is an unknown key.
type rosterDocument struct {
	Roster   string        `json:"roster"`
	Bindings []rosterEntry `json:"bindings"`
}

// rosterOffering is version two: the implementations a host installs, the books
// it brought, or either alone. A document that offers neither is a host that
// said nothing, and is refused rather than joined as an empty contribution.
type rosterOffering struct {
	Roster   string        `json:"roster"`
	Bindings []rosterEntry `json:"bindings,omitempty"`
	Books    []rosterBook  `json:"books,omitempty"`
}

type rosterEntry struct {
	Kind           string   `json:"kind"`
	Implementation string   `json:"implementation"`
	Version        string   `json:"version"`
	Digest         string   `json:"digest"`
	Reads          []string `json:"reads,omitempty"`
	Writes         []string `json:"writes,omitempty"`
}

// rosterBook is one book contract the host wrote down: the name a package may
// declare, the version, and the surface. It is a structural contract. Nothing
// here is a claim about code, and the seal below is checked by the same
// registry that seals an implementation.
type rosterBook struct {
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Surface []string `json:"surface"`
	Digest  string   `json:"digest"`
}

// rosterRegistry owns one roster document as an implementation registry.
//
// Unknown fields are refused. A misspelled "read" would otherwise leave the
// surface empty, seal cleanly against its own mistake, and let the gate admit a
// world on a promise the host never made.
//
// The digest is required and is checked by the registry itself, so there is one
// seal path here and not two. An author who does not yet know the seal may write
// any placeholder: the refusal names the digest the contract actually produces.
func rosterRegistry(source string, document []byte) (genesis.HostRegistry, error) {
	// The form is read first, and by itself, so that each form may then be read
	// under its own strict rules. Reading a document against one form's struct
	// and discovering afterwards that it declared the other is how a key gets
	// silently accepted by the wrong reader.
	declared, err := rosterForm(document)
	if err != nil {
		return genesis.HostRegistry{}, fmt.Errorf("roster %s: %w", source, err)
	}

	var entries []rosterEntry
	var books []rosterBook
	switch declared {
	case rosterFormat:
		var roster rosterDocument
		if err := readOneDocument(document, &roster); err != nil {
			return genesis.HostRegistry{}, fmt.Errorf("roster %s: %w", source, err)
		}
		if len(roster.Bindings) == 0 {
			return genesis.HostRegistry{}, fmt.Errorf("roster %s installs no implementation", source)
		}
		entries = roster.Bindings

	case rosterFormatBooks:
		var offering rosterOffering
		if err := readOneDocument(document, &offering); err != nil {
			return genesis.HostRegistry{}, fmt.Errorf("roster %s: %w", source, err)
		}
		if len(offering.Bindings) == 0 && len(offering.Books) == 0 {
			return genesis.HostRegistry{}, fmt.Errorf(
				"roster %s offers neither an implementation nor a book", source)
		}
		entries, books = offering.Bindings, offering.Books

	default:
		return genesis.HostRegistry{}, fmt.Errorf("roster %s declares the form %q; this gate reads %s",
			source, declared, rosterFormsRead())
	}

	registry, err := ownRoster(entries, books)
	if err != nil {
		return genesis.HostRegistry{}, fmt.Errorf("roster %s: %w", source, err)
	}
	return registry, nil
}

// ownRoster hands both tables to the registry that owns them. The seals are
// checked there and only there: a second implementation of the digest here
// would be a second opinion about what a contract is.
func ownRoster(entries []rosterEntry, books []rosterBook) (genesis.HostRegistry, error) {
	bindings := make([]genesis.HostBinding, 0, len(entries))
	for _, entry := range entries {
		bindings = append(bindings, genesis.HostBinding{
			Kind:           genesis.HostKind(entry.Kind),
			Implementation: entry.Implementation,
			Version:        entry.Version,
			Digest:         spec.Hash(entry.Digest),
			Reads:          entry.Reads,
			Writes:         entry.Writes,
		})
	}
	registry, err := genesis.NewHostRegistry(bindings...)
	if err != nil {
		return genesis.HostRegistry{}, err
	}
	if len(books) == 0 {
		return registry, nil
	}

	offered := make([]genesis.HostBook, 0, len(books))
	for _, book := range books {
		offered = append(offered, genesis.HostBook{
			Name:    book.Name,
			Version: book.Version,
			Surface: book.Surface,
			Digest:  spec.Hash(book.Digest),
		})
	}
	return registry.OfferBooks(offered...)
}

// rosterForm reads only the form a document declares. Unknown keys are not
// judged here, because judging them is the business of the form that owns them.
func rosterForm(document []byte) (string, error) {
	var declared struct {
		Roster string `json:"roster"`
	}
	// Only the first document is read, and what follows it is left alone: a
	// second document is the strict pass's complaint to make, in its own words.
	if err := json.NewDecoder(bytes.NewReader(document)).Decode(&declared); err != nil {
		return "", err
	}
	return declared.Roster, nil
}

// readOneDocument holds a roster file to exactly one document of exactly the
// shape its form declares: unknown keys are refused, and so is anything after
// the document ends.
func readOneDocument(document []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	return refuseTrailingContent(decoder)
}

// refuseTrailingContent holds a roster file to exactly one document. A second
// roster, or anything that is not the end of the file, would leave which claim
// the host made a matter of which one the reader stopped at.
func refuseTrailingContent(decoder *json.Decoder) error {
	var trailing json.RawMessage
	err := decoder.Decode(&trailing)
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return fmt.Errorf("trailing content is unreadable: %w", err)
	}
	return errors.New("more than one document was offered")
}
