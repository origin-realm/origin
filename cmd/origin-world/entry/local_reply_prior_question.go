package entry

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"unicode/utf8"
)

const (
	localPriorReplyOfferFile = "prior-question-offer.json"
	localPriorReplyBodyFile  = "prior-question-supplied.json"
	localPriorOfferLimit     = 2048
	localPriorClaimKind      = "prior-question-claim/v1"
)

var errPriorReplyClosed = bad("This question already has a submitted reply or a reply-verification placeholder; do not attach the previous question")

type localPriorReplyOffer struct {
	LocalDecisionPriorQuestion
	Route    string `json:"route"`
	Target   string `json:"target"`
	Original string `json:"original"`
}

func (offer localPriorReplyOffer) ref() string {
	offer.Ref = ""
	return localHandoffRef("take-prior-question/to-reply/v1", string(packReplyMeta(offer)))
}

func priorReplyTarget(drop, dropID string, question []byte) string {
	return replyDigest("prior-question-target/v1", drop, dropID, string(question))
}

func deliverLocalPriorToReply(drop localDecisionHandoffDrop, result LocalDecisionPriorQuestion, current, prior []byte,
	requireTake bool, recheck func() error) (LocalDecisionPriorQuestion, error) {
	offer := localPriorReplyOffer{
		LocalDecisionPriorQuestion: result, Route: result.Ref,
		Target: priorReplyTarget(drop.path, drop.id, current), Original: replyDigest(string(prior)),
	}
	offer.Ref = offer.ref()
	dir, err := openLocalReplyDirectory(drop.path, drop.id)
	if err != nil {
		return LocalDecisionPriorQuestion{}, bad("Cannot attach the previous question at the original public reply destination without overwriting")
	}
	defer dir.release()

	takeErr := checkLocalPriorTake(drop.path, offer.Ref)
	if errors.Is(takeErr, os.ErrNotExist) {
		if requireTake {
			return LocalDecisionPriorQuestion{}, bad("The current question holder did not explicitly choose to claim the previous question")
		}
		checkOffer := func() error { return checkOpenPriorReply(drop.path, recheck) }
		if err := publishLocalPriorFile(dir, drop.path, localPriorReplyOfferFile, packReplyMeta(offer), checkOffer); err != nil {
			return LocalDecisionPriorQuestion{}, err
		}
		if !priorReplySlotOpen(drop.path) {
			return LocalDecisionPriorQuestion{}, errPriorReplyClosed
		}
		return offer.LocalDecisionPriorQuestion, nil
	}
	if takeErr != nil {
		return LocalDecisionPriorQuestion{}, takeErr
	}

	checkDelivery := func() error {
		if err := matchLocalPriorFile(drop.path, localPriorReplyOfferFile, packReplyMeta(offer)); err != nil {
			return bad("Could not find the original notice for this pair of reply destinations, or the notice has changed")
		}
		if err := checkLocalPriorTake(drop.path, offer.Ref); err != nil {
			return err
		}
		return recheck()
	}
	checkPublish := func() error { return checkOpenPriorReply(drop.path, checkDelivery) }
	err = publishLocalPriorFile(dir, drop.path, localPriorReplyBodyFile, prior, checkPublish)
	result = offer.LocalDecisionPriorQuestion
	switch {
	case errors.Is(err, errPriorReplyClosed), err == nil && !priorReplySlotOpen(drop.path):
		// A reply may have arrived concurrently with the sidecar, so
		// report only their coexistence, not whether we sent it earlier.
		if matchLocalPriorFile(drop.path, localPriorReplyBodyFile, prior) != nil {
			return LocalDecisionPriorQuestion{}, errPriorReplyClosed
		}
		if err := checkDelivery(); err != nil {
			return LocalDecisionPriorQuestion{}, err
		}
		result.Status = "prior_with_reply_occupied"
	case err != nil:
		return LocalDecisionPriorQuestion{}, err
	default:
		result.Status = "provided"
	}
	return result, nil
}

func checkOpenPriorReply(drop string, verify func() error) error {
	if err := verify(); err != nil {
		return err
	}
	if !priorReplySlotOpen(drop) {
		return errPriorReplyClosed
	}
	return nil
}

func priorReplySlotOpen(drop string) bool {
	// Only observe occupation, never open somebody's current reply file.
	_, err := os.Lstat(filepath.Join(drop, localHandoffAnswer))
	return errors.Is(err, os.ErrNotExist) && replySlotUnused(drop)
}

func matchLocalPriorFile(drop, name string, want []byte) error {
	raw, err := readLocalHandoffFile(drop, name, len(want))
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, want) {
		return bad("The previous-question sidecar content at the original reply destination does not match; it will not be overwritten")
	}
	return nil
}

func publishLocalPriorFile(dir localReplyDirectory, drop, name string, data []byte, recheck func() error) error {
	if err := recheck(); err != nil {
		return err
	}
	err := matchLocalPriorFile(drop, name, data)
	if err == nil {
		return recheck() // An exact existing publication is safe to report; never replace.
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	temp, _, err := dir.stage(data)
	if err != nil {
		return bad("Could not prepare the previous-question sidecar")
	}
	defer dir.remove(temp)
	if err := recheck(); err != nil {
		return err
	}
	if err := dir.rename(temp, name); err != nil {
		return bad("Could not confirm no-clobber publication of the previous-question sidecar at the original reply destination")
	}
	return nil
}

// localPriorClaim records the generation this specific private location
// agreed to publish. It is not the answer stub and never leaves that location.
type localPriorClaim struct {
	Kind       string `json:"kind"`
	Holder     string `json:"holder"`
	Ref        string `json:"ref"`
	Generation string `json:"generation"`
}

func (claim localPriorClaim) name() string {
	return "prior-claim-" + localHandoffRef(localPriorClaimKind, claim.Holder, claim.Ref) + ".json"
}

func (claim localPriorClaim) generation(raw string) string {
	return replyDigest(localPriorClaimKind, claim.Holder, claim.Ref, raw)
}

func replyToLocalPrior(ctx context.Context, drop, id, stubFile, privateID string, question []byte, stillFirst func() bool,
	selectPrior func(LocalDecisionPriorQuestion) (string, error)) error {
	if !stillFirst() {
		return bad("A previous question can be claimed voluntarily only before the first reply is submitted")
	}
	raw, err := readLocalHandoffFile(drop, localPriorReplyOfferFile, localPriorOfferLimit)
	var offer localPriorReplyOffer
	if err != nil || !replyMeta(raw, &offer) || offer.Kind != "prior-decision-question/v1" ||
		offer.Status != "available" || offer.QuestionLine != "" || offer.At < 0 ||
		!replyDigestValid(offer.Original) || offer.Target != priorReplyTarget(drop, id, question) || offer.Ref != offer.ref() {
		return bad("There is no verifiable notice for the previous question at the original reply destination")
	}

	checkOffer := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !stillFirst() || !sameReplyQuestion(drop, id, question) ||
			matchLocalPriorFile(drop, localPriorReplyOfferFile, raw) != nil {
			return bad("The original public reply destination or previous-question notice has changed")
		}
		return nil
	}
	if err := checkOffer(); err != nil {
		return err
	}
	private := filepath.Dir(stubFile)
	claim := localPriorClaim{
		Kind: localPriorClaimKind, Ref: offer.Ref,
		Holder: localHandoffRef(localPriorClaimKind, stubFile, privateID),
	}
	claimName := claim.name()
	if claimName == filepath.Base(stubFile) {
		return bad("A private question-claim receipt cannot be used as the answer stub")
	}
	receipt, receiptErr := readLocalHandoffFile(private, claimName, localReplyMetaLimit)
	takeErr := checkLocalPriorTake(drop, offer.Ref)
	if errors.Is(takeErr, os.ErrNotExist) {
		if !errors.Is(receiptErr, os.ErrNotExist) {
			return bad("A question-claim receipt exists at the private location, but the explicit selection at the original destination was not verified; do not submit another reply")
		}
		pick, err := selectPrior(offer.LocalDecisionPriorQuestion)
		if err != nil || pick == "" {
			return err
		}
		if pick != offer.Ref {
			return bad("The input is not the complete ref from this notice; nothing was claimed")
		}
		return publishLocalPriorClaim(drop, id, private, privateID, claim, checkOffer)
	}
	if takeErr != nil {
		return takeErr
	}
	var stored localPriorClaim
	if receiptErr != nil || !replyMeta(receipt, &stored) || stored.Kind != claim.Kind ||
		stored.Holder != claim.Holder || stored.Ref != claim.Ref || !replyDigestValid(stored.Generation) {
		return bad("There is no matching question-claim receipt at the current private stub location; do not take over someone else's claim")
	}
	checkClaim := func() error {
		if err := checkOffer(); err != nil {
			return err
		}
		take, _, err := readLocalHandoffFileSnapshot(drop, localHandoffPriorTakeFile, len(claim.Ref)+1, true, func(generation string) bool {
			return claim.generation(generation) == stored.Generation
		})
		if err != nil || string(take) != claim.Ref+"\n" ||
			matchLocalPriorFile(private, claimName, receipt) != nil || !stillFirst() {
			return bad("The explicit selection at the original destination or its corresponding private question-claim receipt has changed")
		}
		return nil
	}
	if err := checkClaim(); err != nil {
		return err
	}
	prior, err := readLocalHandoffFile(drop, localPriorReplyBodyFile, localQuestionLimit+1)
	if errors.Is(err, os.ErrNotExist) {
		offer.Status = "awaiting_prior"
	} else if err != nil || replyDigest(string(prior)) != offer.Original || !bytes.HasSuffix(prior, []byte{'\n'}) ||
		!utf8.Valid(prior) || object(prior) != nil {
		return bad("The supplied previous question is not the original text from the original notice")
	} else {
		offer.Status = "provided"
		offer.QuestionLine = string(prior)
	}
	if err := checkClaim(); err != nil {
		return err
	}
	_, err = selectPrior(offer.LocalDecisionPriorQuestion)
	return err
}

func publishLocalPriorClaim(drop, id, private, privateID string, claim localPriorClaim, checkOffer func() error) error {
	publicPin, err := openLocalReplyDirectory(drop, id)
	if err != nil {
		return bad("Could not publish the explicit claim at the original reply destination")
	}
	defer publicPin.release()
	privatePin, err := openLocalReplyDirectory(private, privateID)
	if err != nil {
		return bad("Could not leave a question-claim receipt at the selected private location; no explicit selection was published")
	}
	defer privatePin.release()
	checkChoice := func() error {
		if err := checkOffer(); err != nil {
			return err
		}
		if _, err := os.Lstat(filepath.Join(drop, localPriorReplyBodyFile)); !errors.Is(err, os.ErrNotExist) {
			return bad("A previous-question sidecar predates this explicit selection; it was not claimed")
		}
		if _, err := os.Lstat(filepath.Join(drop, localHandoffPriorTakeFile)); !errors.Is(err, os.ErrNotExist) {
			return bad("The public destination already has an explicit claim; do not take it over or resubmit")
		}
		return nil
	}
	if err := checkChoice(); err != nil {
		return err
	}
	temp, generation, err := publicPin.stage([]byte(claim.Ref + "\n"))
	if err != nil || generation == "" {
		if temp != "" {
			_ = publicPin.remove(temp)
		}
		return bad("Could not prepare a verifiable explicit claim")
	}
	defer publicPin.remove(temp)
	claim.Generation = claim.generation(generation)
	if err := privatePin.publish(claim.name(), packReplyMeta(claim)); err != nil {
		return bad("Could not establish a question-claim receipt at the private location; no explicit selection was published")
	}
	if err := checkChoice(); err != nil {
		return err
	}
	if err := publicPin.rename(temp, localHandoffPriorTakeFile); err != nil {
		return bad("Could not confirm publication of the explicit claim; use the same private location for checking only and do not submit again")
	}
	return nil
}

func unusedPriorReply(drop, private, privateID, stubFile string) bool {
	id, err := localHandoffDropID(private)
	if err != nil || id != privateID || !priorReplySlotOpen(drop) {
		return false
	}
	_, err = os.Lstat(stubFile)
	return errors.Is(err, os.ErrNotExist)
}
