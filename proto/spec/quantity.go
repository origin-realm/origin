package spec

import (
	"errors"
	"fmt"
)

// Quantity is a value, and a declared word for how that value is written.
// Recovery consults the word and admits the writings that word names. The
// closed set of words is the set the installing rulebook installs; it is
// not a flat list this package owns in the abstract.
//
// These are the conditions, and every unmet one refuses; none is skipped
// silently:
//
//  1. conventional recovers one three-part writing and the envelope that
//     writing carries. An envelope that disagrees in unit with its value
//     is refused.
//  2. interval recovers two three-part writings as the closed ends, as one
//     quantity. Its ends are not two points a caller is trusted to keep
//     together.
//  3. none recovers a positive word that no value exists.
//  4. bound recovers one three-part writing as a limit the quantity does
//     not cross, the side that limit is on, and whether the side is
//     strict or inclusive. It is not a centre and it is not an end of a
//     closed interval. The printed form of a limit is a loss: Earth's
//     inequality strings are prose, not this writing.
//  5. A word the installing book does not install is refused by that word.
//  6. A three-part writing with no word is not a quantity.
//  7. Two ends that disagree in unit are refused. Two ends that disagree
//     in decimal place are two records held as one quantity: precision is
//     identity of each end, not a well-formedness of the interval.
//
// A quantity is a canonical value, not a declaration class.
type Quantity struct {
	// Field order is json-name alphabetical so CanonicalBytes of the typed
	// writing matches CanonicalBytes of the same object recovered as a map.
	// Measurement already has that luck (digits, position, unit). Quantity
	// would otherwise be two records of one meaning.
	Envelope    *Measurement  `json:"envelope,omitempty"`
	Ends        []Measurement `json:"ends,omitempty"`
	Inclusivity string        `json:"inclusivity,omitempty"`
	Side        string        `json:"side,omitempty"`
	Value       *Measurement  `json:"value,omitempty"`
	Word        string        `json:"word,omitempty"`
}

// ErrNotQuantity is the named refusal when a value does not name a writing.
var ErrNotQuantity = errors.New("value is not a quantity")

// WritingsInstalledBy returns the closed set of quantity writings the named
// rulebook installs. The set is keyed by the book, not compiled as a flat
// package constant: a later cut moves the table, and a flat list would have
// to be redesigned. Callers receive a copy; mutating it cannot widen the book.
func WritingsInstalledBy(book string) ([]string, error) {
	// Membership is not counted here: it was already counted at admission,
	// and counting it again could only answer from the compiled list.
	name := installedBookName(book)
	writings, installed := writingsByInstallingBook[name]
	if !installed {
		return nil, fmt.Errorf("rulebook %q installs no quantity writings", name)
	}
	copied := make([]string, len(writings))
	copy(copied, writings)
	return copied, nil
}

func installedBookName(book string) string {
	if book == "" {
		return RulebookRealm
	}
	return book
}

// writingsByInstallingBook is the closed set of writings, keyed by the
// installing book. The Realm floor retains the existing four, and Terra
// installs those four when a Host explicitly offers that book. Production
// knowledge of Terra's meanings does not add it to the installed floor.
// There is no widening of an installed book in place.
var writingsByInstallingBook = map[string][]string{
	RulebookRealm: {
		"conventional",
		"interval",
		"none",
		"bound",
	},
	RulebookTerra: {
		"conventional",
		"interval",
		"none",
		"bound",
	},
}

// AsQuantity recovers a quantity from a canonical value: the typed writing,
// the encoder's ordered object, or a map. The book names the closed set of
// writings that may be admitted. A value that is not a quantity is
// ErrNotQuantity. A value that names a writing this book does not install
// is refused by that word.
func AsQuantity(value any, book string) (Quantity, error) {
	switch typed := value.(type) {
	case Quantity:
		return sanctifyQuantity(typed, book)
	case *Quantity:
		if typed == nil {
			return Quantity{}, ErrNotQuantity
		}
		return sanctifyQuantity(*typed, book)
	case map[string]any:
		return quantityFromMap(typed, book)
	case orderedObject:
		entries := make(map[string]any, len(typed))
		for _, entry := range typed {
			if _, duplicated := entries[entry.key]; duplicated {
				return Quantity{}, fmt.Errorf("quantity refuses duplicated key %q", entry.key)
			}
			entries[entry.key] = entry.value
		}
		return quantityFromMap(entries, book)
	default:
		return Quantity{}, ErrNotQuantity
	}
}

func sanctifyQuantity(quantity Quantity, book string) (Quantity, error) {
	if err := refuseUninstalledWord(quantity.Word, book); err != nil {
		return Quantity{}, err
	}
	switch quantity.Word {
	case "conventional":
		return recoverConventional(quantity.Value, quantity.Envelope, quantity.Ends, quantity.Side, quantity.Inclusivity)
	case "interval":
		return recoverInterval(quantity.Ends, quantity.Value, quantity.Envelope, quantity.Side, quantity.Inclusivity)
	case "none":
		return recoverNone(quantity.Value, quantity.Envelope, quantity.Ends, quantity.Side, quantity.Inclusivity)
	case "bound":
		return recoverBound(quantity.Value, quantity.Envelope, quantity.Ends, quantity.Side, quantity.Inclusivity)
	default:
		return Quantity{}, fmt.Errorf("quantity word %q is named by rulebook %q and is not implemented", quantity.Word, installedBookName(book))
	}
}

func quantityFromMap(entries map[string]any, book string) (Quantity, error) {
	rawWord, present := entries["word"]
	if !present {
		return Quantity{}, ErrNotQuantity
	}
	word, ok := rawWord.(string)
	if !ok {
		return Quantity{}, errors.New("quantity word is not text")
	}
	if err := refuseUninstalledWord(word, book); err != nil {
		return Quantity{}, err
	}
	switch word {
	case "conventional":
		if err := refuseForeignQuantityKeys(entries, "word", "value", "envelope"); err != nil {
			return Quantity{}, err
		}
		value, err := requiredMeasurement(entries, "value")
		if err != nil {
			return Quantity{}, err
		}
		envelope, err := requiredMeasurement(entries, "envelope")
		if err != nil {
			return Quantity{}, err
		}
		return recoverConventional(&value, &envelope, nil, "", "")
	case "interval":
		if err := refuseForeignQuantityKeys(entries, "word", "ends"); err != nil {
			return Quantity{}, err
		}
		ends, err := closedEnds(entries)
		if err != nil {
			return Quantity{}, err
		}
		return recoverInterval(ends, nil, nil, "", "")
	case "none":
		if err := refuseForeignQuantityKeys(entries, "word"); err != nil {
			return Quantity{}, err
		}
		return recoverNone(nil, nil, nil, "", "")
	case "bound":
		if err := refuseForeignQuantityKeys(entries, "word", "value", "side", "inclusivity"); err != nil {
			return Quantity{}, err
		}
		value, err := requiredMeasurement(entries, "value")
		if err != nil {
			return Quantity{}, err
		}
		side, err := optionalQuantityText(entries, "side")
		if err != nil {
			return Quantity{}, err
		}
		inclusivity, err := optionalQuantityText(entries, "inclusivity")
		if err != nil {
			return Quantity{}, err
		}
		return recoverBound(&value, nil, nil, side, inclusivity)
	default:
		return Quantity{}, fmt.Errorf("quantity word %q is named by rulebook %q and is not implemented", word, installedBookName(book))
	}
}

func refuseUninstalledWord(word, book string) error {
	if word == "" {
		return errors.New("quantity refuses a writing with no word")
	}
	writings, err := WritingsInstalledBy(book)
	if err != nil {
		return err
	}
	if contains(writings, word) {
		return nil
	}
	return fmt.Errorf("quantity word %q is not installed by rulebook %q", word, installedBookName(book))
}

func recoverConventional(value, envelope *Measurement, ends []Measurement, side, inclusivity string) (Quantity, error) {
	if value == nil {
		return Quantity{}, errors.New("quantity conventional is missing its three-part writing")
	}
	if envelope == nil {
		return Quantity{}, errors.New("quantity conventional is missing its envelope")
	}
	if len(ends) != 0 {
		return Quantity{}, errors.New("quantity conventional refuses a second writing of closed ends")
	}
	if side != "" || inclusivity != "" {
		return Quantity{}, errors.New("quantity conventional refuses a bound side")
	}
	if value.Unit != envelope.Unit {
		return Quantity{}, fmt.Errorf("quantity conventional refuses different units %q and %q", value.Unit, envelope.Unit)
	}
	return Quantity{
		Word:     "conventional",
		Value:    ownedMeasurement(*value),
		Envelope: ownedMeasurement(*envelope),
	}, nil
}

func recoverInterval(ends []Measurement, value, envelope *Measurement, side, inclusivity string) (Quantity, error) {
	if value != nil || envelope != nil {
		return Quantity{}, errors.New("quantity interval refuses a centre")
	}
	if side != "" || inclusivity != "" {
		return Quantity{}, errors.New("quantity interval refuses a bound side")
	}
	if len(ends) != 2 {
		return Quantity{}, fmt.Errorf("quantity interval refuses %d writings as its closed ends; it is two", len(ends))
	}
	if ends[0].Unit != ends[1].Unit {
		return Quantity{}, fmt.Errorf("quantity interval refuses different units %q and %q", ends[0].Unit, ends[1].Unit)
	}
	return Quantity{
		Word: "interval",
		Ends: []Measurement{ends[0], ends[1]},
	}, nil
}

func recoverNone(value, envelope *Measurement, ends []Measurement, side, inclusivity string) (Quantity, error) {
	if value != nil || envelope != nil || len(ends) != 0 || side != "" || inclusivity != "" {
		return Quantity{}, errors.New("quantity none refuses a value as well as the positive word")
	}
	return Quantity{Word: "none"}, nil
}

func recoverBound(value, envelope *Measurement, ends []Measurement, side, inclusivity string) (Quantity, error) {
	if value == nil {
		return Quantity{}, errors.New("quantity bound is missing its three-part writing")
	}
	if envelope != nil {
		return Quantity{}, errors.New("quantity bound refuses an envelope")
	}
	if len(ends) != 0 {
		return Quantity{}, errors.New("quantity bound refuses closed ends")
	}
	if err := admitBoundSide(side); err != nil {
		return Quantity{}, err
	}
	if err := admitBoundInclusivity(inclusivity); err != nil {
		return Quantity{}, err
	}
	return Quantity{
		Word:        "bound",
		Value:       ownedMeasurement(*value),
		Side:        side,
		Inclusivity: inclusivity,
	}, nil
}

func admitBoundSide(side string) error {
	switch side {
	case "upper", "lower":
		return nil
	case "":
		return errors.New("quantity bound is missing its side")
	default:
		return fmt.Errorf("quantity bound side %q is neither upper nor lower", side)
	}
}

func admitBoundInclusivity(inclusivity string) error {
	switch inclusivity {
	case "strict", "inclusive":
		return nil
	case "":
		return errors.New("quantity bound is missing whether its side is strict or inclusive")
	default:
		return fmt.Errorf("quantity bound inclusivity %q is neither strict nor inclusive", inclusivity)
	}
}

func refuseForeignQuantityKeys(entries map[string]any, admitted ...string) error {
	allowed := make(map[string]struct{}, len(admitted))
	for _, key := range admitted {
		allowed[key] = struct{}{}
	}
	var first string
	found := false
	for key := range entries {
		if _, ok := allowed[key]; ok {
			continue
		}
		if !found || key < first {
			first = key
			found = true
		}
	}
	if found {
		return fmt.Errorf("quantity refuses unknown key %q", first)
	}
	return nil
}

func requiredMeasurement(entries map[string]any, key string) (Measurement, error) {
	raw, present := entries[key]
	if !present {
		return Measurement{}, fmt.Errorf("quantity %s is missing", key)
	}
	measurement, ok := AsMeasurement(raw)
	if !ok {
		return Measurement{}, fmt.Errorf("quantity %s is not a three-part writing", key)
	}
	return measurement, nil
}

func optionalQuantityText(entries map[string]any, key string) (string, error) {
	raw, present := entries[key]
	if !present {
		return "", nil
	}
	text, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("quantity %s is not text", key)
	}
	return text, nil
}

func closedEnds(entries map[string]any) ([]Measurement, error) {
	raw, present := entries["ends"]
	if !present {
		return nil, errors.New("quantity interval is missing its closed ends")
	}
	elements, err := quantityEndElements(raw)
	if err != nil {
		return nil, err
	}
	ends := make([]Measurement, len(elements))
	for index, element := range elements {
		measurement, ok := AsMeasurement(element)
		if !ok {
			return nil, fmt.Errorf("quantity interval end %d is not a three-part writing", index)
		}
		ends[index] = measurement
	}
	return ends, nil
}

func quantityEndElements(raw any) ([]any, error) {
	switch typed := raw.(type) {
	case []any:
		return typed, nil
	case []Measurement:
		elements := make([]any, len(typed))
		for index, measurement := range typed {
			elements[index] = measurement
		}
		return elements, nil
	default:
		return nil, errors.New("quantity interval ends are not a pair of writings")
	}
}

func ownedMeasurement(measurement Measurement) *Measurement {
	copied := Measurement{
		Digits:   measurement.Digits,
		Position: measurement.Position,
		Unit:     measurement.Unit,
	}
	return &copied
}
