package resident

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const (
	keptWalkPrefix  = "walk:kept:"
	keptWalkConsent = "I agree to share the selected kept material and the hint below at this installation with everyone who visits, including future visitors."
)

var (
	errKeptWalkScope    = errors.New("No browsable hint could be verified. This does not mean that no material exists.")
	errKeptWalkConsent  = errors.New("Could not verify consent for the selected item. No original was returned. Reopen --work-scope resident browse in the original program to check again")
	errKeptWalkOriginal = errors.New("The selected original could not be verified at this time; no original was returned")
	errKeptWalkChanged  = errors.New("The shared item reference changed. No material was returned. Reopen --work-scope resident browse in the original program to check again")
)

type keptWalkOffer struct {
	Ref    oh.Ref
	Anchor oh.Ref
	Path   string
	Hint   string
}

// KeptWalkScope is the independent single-original projection of WorkScope.
type KeptWalkScope struct {
	config   *WorkScope
	audience string
	offers   []keptWalkOffer
}

func ReadKeptWalkScope(program string) (*KeptWalkScope, error) {
	config, err := readWorkScopeConfig(program)
	if errors.Is(err, errWorkScopeMissing) {
		return nil, errors.New("No work-scope.txt exists alongside this executable; browsing is not enabled")
	}
	if err != nil {
		return nil, errKeptWalkScope
	}
	audience, err := keptWalkAudience(config)
	if err != nil {
		return nil, err
	}
	scope := &KeptWalkScope{config: config, audience: audience}
	seen := make(map[keptWalkOffer]bool)

	for _, line := range workScopeLines(config.raw) {
		spec, offered := strings.CutPrefix(strings.TrimSuffix(line, "\r"), keptWalkPrefix)
		if !offered {
			continue
		}

		parts := strings.Split(spec, "\t")
		if len(parts) != 3 {
			continue
		}
		ref, anchor, _ := strings.Cut(parts[0], ":")
		offer := keptWalkOffer{
			Ref: oh.Ref(ref), Anchor: oh.Ref(anchor), Path: cleanWorkScopePath(parts[1]), Hint: parts[2],
		}
		if offer.valid() && !seen[offer] {
			seen[offer] = true
			scope.offers = append(scope.offers, offer)
		}
	}

	return scope, nil
}

func keptWalkAudience(config *WorkScope) (string, error) {
	path, err := filepath.EvalSymlinks(config.programDir)
	if err != nil || !config.programIdentity.unchanged(config.programDir) {
		return "", errKeptWalkScope
	}
	return filepath.Join(path, WorkScopeFile), nil
}

func (o keptWalkOffer) valid() bool {
	return rules.ValidRef(o.Ref) && rules.ValidRef(o.Anchor) && o.Path != "" && validKeptWalkHint(o.Hint)
}

func validKeptWalkHint(hint string) bool {
	return strings.TrimSpace(hint) != "" && len(hint) <= maxKeptMaterialLabel &&
		utf8.ValidString(hint) && !strings.ContainsFunc(hint, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	}) && !seatbudget.ContainsCredential(hint, "")
}

func (o keptWalkOffer) consent(audience string) []byte {
	return []byte(keptWalkConsent + "\nThis is not a new experience, identity verification, or proof of provenance.\nInstallation: " + audience +
		"\nOriginal ledger: " + o.Path + "\nOriginal kept-material fingerprint: " + string(o.Ref) + "\nBrowse hint: " + o.Hint + "\n")
}

func (o keptWalkOffer) selection(audience string) oh.Ref {
	return oh.Digest(struct {
		Audience string
		Offer    keptWalkOffer
	}{audience, o})
}

type KeptWalkProposal struct {
	OfferLine  string `json:"offerLine"`
	ConsentRef oh.Ref `json:"consentRef"`
	Meaning    string `json:"meaning"`
}

// OfferKeptWalkOriginal retains a consent slip in the existing ordinary
// kept format. The operator, not this process, vouches for authority to offer.
func OfferKeptWalkOriginal(ctx context.Context, program, dir string, ref oh.Ref, hint string) (KeptWalkProposal, error) {
	path, identity := workScopeDirectory(dir)
	if !rules.ValidRef(ref) || !validKeptWalkHint(hint) || len(identity) == 0 {
		return KeptWalkProposal{}, errors.New("To offer material for browsing, specify the original kept-material fingerprint and the standalone local source ledger. The hint must be nonempty UTF-8 on one line, at most 96 bytes, with no control characters or access credentials")
	}
	config, err := locateWorkScope(program)
	if err != nil {
		return KeptWalkProposal{}, err
	}
	audience, err := keptWalkAudience(config)
	if err != nil {
		return KeptWalkProposal{}, err
	}
	book, snapshot, anchor, err := keptVolume(ctx, path)
	if err != nil || !identity.unchanged(path) {
		return KeptWalkProposal{}, errKeptWalkOriginal
	}
	if !OrdinaryMaterialWork(snapshot) || snapshot.Sealed() {
		return KeptWalkProposal{}, errKeptWrite
	}
	materials := keptVolumeMaterials(book, anchor)
	original, err := materials.read(ctx, ref)
	if err != nil || bytes.HasPrefix(original.Body, []byte(keptWalkConsent)) {
		return KeptWalkProposal{}, errKeptWalkOriginal
	}
	offer := keptWalkOffer{Ref: ref, Anchor: anchor, Path: path, Hint: hint}
	body := offer.consent(audience)
	if err := ValidateKeptMaterial(hint, body); err != nil {
		return KeptWalkProposal{}, err
	}
	recheck := func(oh.Snapshot) error {
		if !config.programIdentity.unchanged(config.programDir) || !identity.unchanged(path) {
			return errKeptWalkChanged
		}
		return nil
	}
	receipt, err := materials.publish(ctx, hint, body, recheck)
	if err != nil {
		return KeptWalkProposal{}, err
	}
	return KeptWalkProposal{
		OfferLine:  keptWalkPrefix + string(ref) + ":" + string(anchor) + "\t" + path + "\t" + hint,
		ConsentRef: receipt.Ref,
		Meaning:    "Consent to share was recorded in the original ledger, but the work scope has not been changed. The proposal contains a local path. If an authorized scope administrator explicitly lists it in work-scope.txt alongside this executable, everyone who visits this installation, including future visitors, can browse this one item. Share it only if you are authorized to do so. The program does not verify the author's identity or substitute for system permissions.",
	}, nil
}

type checkedKeptWalkOffer struct {
	materials keptMaterialScope
	consent   oh.Ref
	identity  scopePathIdentity
}

func (o keptWalkOffer) verify(ctx context.Context, audience string) (checkedKeptWalkOffer, error) {
	path, identity := workScopeDirectory(o.Path)
	if len(identity) == 0 {
		return checkedKeptWalkOffer{}, errKeptWalkOriginal
	}
	// For discovery, do not replay the source ledger, list the directory,
	// or open the original. The only object read is the exact consent slip.
	book, err := keptDirectoryAt(path)
	if err != nil {
		return checkedKeptWalkOffer{}, errKeptWalkOriginal
	}
	materials := keptVolumeMaterials(book, o.Anchor)
	_, consent, err := materials.record(o.Hint, o.consent(audience))
	if err != nil {
		return checkedKeptWalkOffer{}, errKeptWalkOriginal
	}
	checked := checkedKeptWalkOffer{materials: materials, consent: consent, identity: identity}
	if err := checked.recheck(ctx); err != nil {
		return checkedKeptWalkOffer{}, err
	}
	return checked, nil
}

func (o checkedKeptWalkOffer) recheck(ctx context.Context) error {
	_, err := o.materials.read(ctx, o.consent)
	if err != nil || !o.identity.unchanged(o.materials.book.path) {
		return errKeptWalkOriginal
	}
	return nil
}

type KeptWalkHint struct {
	Hint      string
	Selection oh.Ref
}

func (s *KeptWalkScope) Hints(ctx context.Context) ([]KeptWalkHint, error) {
	hints := make([]KeptWalkHint, 0, len(s.offers))
	for _, offer := range s.offers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := offer.verify(ctx, s.audience); err == nil {
			hints = append(hints, KeptWalkHint{Hint: offer.Hint, Selection: offer.selection(s.audience)})
		}
	}
	if len(hints) == 0 {
		return nil, errKeptWalkScope
	}
	return hints, nil
}

func (s *KeptWalkScope) Unchanged() error {
	if s.config.ConfigUnchanged() != nil {
		return errKeptWalkChanged
	}
	return nil
}

type KeptWalkOriginal struct {
	Body    []byte
	checked checkedKeptWalkOffer
}

func (s *KeptWalkScope) RecheckSelection(ctx context.Context, original KeptWalkOriginal) error {
	if original.checked.recheck(ctx) != nil || s.Unchanged() != nil {
		return errKeptWalkConsent
	}
	return nil
}

// Read proves current consent before opening the bound original.
func (s *KeptWalkScope) Read(ctx context.Context, selection oh.Ref) (KeptWalkOriginal, error) {
	if s.Unchanged() != nil {
		return KeptWalkOriginal{}, errKeptWalkConsent
	}
	for _, offer := range s.offers {
		if offer.selection(s.audience) != selection {
			continue
		}
		checked, err := offer.verify(ctx, s.audience)
		if err != nil {
			return KeptWalkOriginal{}, errKeptWalkConsent
		}
		original, err := ReadKeptMaterial(ctx, offer.Path, offer.Anchor, offer.Ref)
		if err != nil || bytes.HasPrefix(original.Body, []byte(keptWalkConsent)) {
			return KeptWalkOriginal{}, errKeptWalkOriginal
		}
		return KeptWalkOriginal{Body: original.Body, checked: checked}, nil
	}
	return KeptWalkOriginal{}, errKeptWalkConsent
}
