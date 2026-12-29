package genesis

import (
	"encoding/json"
	"errors"
	"fmt"
)

// MarshalHostRosterV2 renders an operator's registrations for sanctify-aion.
// The roster is a checker input, not a realm declaration or evidence that the
// corresponding code ran. Version 2 cannot describe a book's value readers.
func MarshalHostRosterV2(registry HostRegistry) ([]byte, error) {
	type binding struct {
		Kind           HostKind `json:"kind"`
		Implementation string   `json:"implementation"`
		Version        string   `json:"version"`
		Digest         string   `json:"digest"`
		Reads          []string `json:"reads,omitempty"`
		Writes         []string `json:"writes,omitempty"`
	}
	type book struct {
		Name    string   `json:"name"`
		Version string   `json:"version"`
		Surface []string `json:"surface"`
		Digest  string   `json:"digest"`
	}
	doc := struct {
		Roster   string    `json:"roster"`
		Bindings []binding `json:"bindings,omitempty"`
		Books    []book    `json:"books,omitempty"`
	}{Roster: "origin-host-roster/2"}

	for _, b := range registry.Bindings() {
		doc.Bindings = append(doc.Bindings, binding{
			Kind: b.Kind, Implementation: b.Implementation, Version: b.Version,
			Digest: string(b.Digest), Reads: b.Reads, Writes: b.Writes,
		})
	}
	for _, b := range registry.Books() {
		if b.Values != nil {
			return nil, fmt.Errorf("host roster v2 cannot represent value readers for book %q", b.Name)
		}
		doc.Books = append(doc.Books, book{
			Name: b.Name, Version: b.Version, Surface: b.Surface, Digest: string(b.Digest),
		})
	}
	if len(doc.Bindings) == 0 && len(doc.Books) == 0 {
		return nil, errors.New("host roster v2 requires at least one implementation or book")
	}
	return json.MarshalIndent(doc, "", "  ")
}
