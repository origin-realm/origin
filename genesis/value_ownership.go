package genesis

import (
	"fmt"
	"sort"

	"github.com/origin-realm/origin/proto/spec"
)

func orderedValuePaths(values map[string]any) []string {
	paths := make([]string, 0, len(values))
	for path := range values {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

// ownFieldValues resolves a field's kind before canonical copying can erase raw
// duplicate keys. It grants no admission: the field validator still runs at the
// actual ingress. Old kinds keep their existing representation path.
func ownFieldValues(values map[string]any, catalog spec.SemanticFieldCatalog, canonicalPaths bool) (map[string]any, error) {
	owned := make(map[string]any, len(values))
	for _, path := range orderedValuePaths(values) {
		address := path
		lookup, lookupErr := spec.CanonicalAddress(path)
		if canonicalPaths {
			if lookupErr != nil {
				return nil, lookupErr
			}
			address = lookup
		}
		if _, duplicate := owned[address]; duplicate {
			return nil, fmt.Errorf("output repeats canonical path %q", address)
		}
		component, declared := catalog.Component(lookup)
		var value any
		var err error
		if declared {
			value, err = catalog.Values().OwnValue(component.Kind, values[path], catalog.Rulebook())
		} else {
			// Law effect keys bind before summoning, including the subject role
			// for admission-created bodies. Unused, unknown output keys retain
			// their old ownership behavior and grant no writable address.
			value, err = spec.CanonicalValue(values[path])
		}
		if err != nil {
			return nil, fmt.Errorf("output at %s cannot be owned: %w", address, err)
		}
		owned[address] = value
	}
	return owned, nil
}
