package chronos

import (
	"fmt"
	"reflect"

	"github.com/origin-realm/origin"
)

// CopyLegacyValue takes an independent copy of a legacy value, preserving its
// concrete Go types without canonical conversion. An empty json.RawMessage
// represents null: nil in an interface and a nil RawMessage in a concrete slot.
// A value with references that cannot be copied is rejected.
func CopyLegacyValue(value any) (any, error) {
	state := opaqueCopyState{
		copies: make(map[opaqueReference]reflect.Value),
		active: make(map[opaqueReference]bool),
	}
	// Walk the root as an interface slot, including for the null convention.
	copied, err := state.copy(reflect.ValueOf(&value).Elem())
	if err != nil {
		return nil, err
	}
	return copied.Interface(), nil
}

// CheckLegacyInscriptionEncoding tries the value and format checks that the
// legacy writer uses. It does not write, reserve a place, or carry the encoded
// bytes into a later InscribeWithWill call.
func (l *Ledger) CheckLegacyInscriptionEncoding(will *origin.Will, decree *origin.Decree) error {
	if decree == nil {
		return origin.NewLament(origin.LamentInvalid, "a void decree cannot be inscribed")
	}
	if decree.Seal == "" {
		return origin.NewLament(origin.LamentInvalid, "a decree without a seal is a voice without a name — it cannot be inscribed")
	}
	l.seal.RLock()
	persistent := l.journal != nil
	l.seal.RUnlock()
	ownedDecree, err := ownedLegacyDecree(decree, persistent, persistent)
	if err != nil {
		return origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("decree %s bears a value history cannot own", decree.Seal)).Wrap(err)
	}
	ownedWill, err := ownedLegacyWill(will, persistent)
	if err != nil {
		return origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("the will bound to decree %s bears a value history cannot own", decree.Seal)).Wrap(err)
	}
	if persistent {
		if _, err := prepareLegacyVerse(ownedWill, ownedDecree); err != nil {
			return origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("chronos: cannot restore decree %s; check its JSON and registered component types before retrying", ownedDecree.Seal)).Wrap(err)
		}
	}
	return nil
}
