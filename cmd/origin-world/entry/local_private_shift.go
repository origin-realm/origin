package entry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/proto/spec"
)

// PrivateShiftProgram is a trusted host adapter, never a public World
// projection. The engine selects the two already authorized locations.
// Only Frame's result may be published, never the native save or a receipt pin.
type PrivateShiftProgram struct {
	World, Version string
	Start          func(context.Context, string) (spec.Hash, error)
	Frame          func(context.Context, string, spec.Hash, int) (json.RawMessage, error)
	Seal           func(context.Context, string, spec.Hash, int, json.RawMessage, string) (spec.Hash, bool, error)
	Verify         func(context.Context, string, spec.Hash, spec.Hash, int) error
}

type PrivateShiftRegistry func(string) (PrivateShiftProgram, bool)

// PrivateShiftStatus is for the local operator, not the answering channel.
// A partial operation blocks delivery: it never asks the same question again.
type PrivateShiftStatus struct {
	State              string `json:"state"`
	Sealed             int    `json:"sealed,omitempty"`
	ReceiptUnconfirmed bool   `json:"receipt_unconfirmed,omitempty"`
}
type privateDrop struct{ Path, Physical string }
type privateRoute struct {
	Kind, World, Program, Host string
	Drops                      [2]privateDrop
}
type privateCut struct {
	Route, Prior, Save, Turn, Generation string
	Pin                                  spec.Hash
}
type privateClaim struct{ Cut string }
type privateEnd struct {
	Claim string
	Pin   spec.Hash
}
type privateShift struct {
	root, save string
	host       localReplyDirectory
	route      privateRoute
	program    PrivateShiftProgram
}

const (
	privateRouteKind = "origin.private-shift/1"
	privateRouteName = "private-route.json"
	privateEndName   = "complete.json"
	privateSealed    = "private_decision_sealed"
)

var errPrivateShift = bad("Private handoff is incomplete or no longer matches its original locations. Preserve it; do not reissue or resubmit.")

func shiftName(slot int, tag string) string {
	if slot == 0 {
		return "first-" + tag + ".json"
	}
	return "second-" + tag + ".json"
}

func emptyShiftDir(dir string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	return errors.Is(err, io.EOF)
}

func shiftSeparate(a, b string) bool {
	for _, p := range [][2]string{{a, b}, {b, a}} {
		if rel, err := filepath.Rel(p[0], p[1]); err == nil && filepath.IsLocal(rel) {
			return false
		}
	}
	return true
}

func (s *privateShift) checkRoute() bool {
	if id, err := localHandoffDropID(s.root); err != nil || id != s.route.Host {
		return false
	}
	for i, d := range s.route.Drops {
		if !filepath.IsAbs(d.Path) || d.Path != filepath.Clean(d.Path) || filepath.Base(d.Path) != localHandoffPublic ||
			!shiftSeparate(s.root, filepath.Dir(d.Path)) {
			return false
		}
		id, err := localHandoffDropID(d.Path)
		if err != nil || id != d.Physical || id == s.route.Host {
			return false
		}
		if i == 1 && (id == s.route.Drops[0].Physical || !shiftSeparate(filepath.Dir(d.Path), filepath.Dir(s.route.Drops[0].Path))) {
			return false
		}
	}
	return true
}

func (s *privateShift) read(name string, v any) error {
	data, err := readLocalHandoffFile(s.root, name, 64<<10)
	if err != nil {
		return err
	}
	if !replyMeta(data, v) {
		return errPrivateShift
	}
	return nil
}

func (s *privateShift) openEngine(e Engine, lookup PrivateShiftRegistry) error {
	program, ok := lookup(s.route.World)
	if !ok || program.World != s.route.World || program.Version == "" || program.Version != s.route.Program ||
		program.Start == nil || program.Frame == nil || program.Seal == nil || program.Verify == nil || !s.checkRoute() {
		return errPrivateShift
	}
	if _, err := e.selectProgram(program.World); err != nil {
		return errPrivateShift
	}
	s.program = program
	return nil
}

// OpenPrivateShift binds two existing, operator-approved private reply
// locations, in order, exactly once. Directory identity detects substitution;
// it does not authenticate a person or grant filesystem access.
func (e Engine) OpenPrivateShift(ctx context.Context, lookup PrivateShiftRegistry, world string, locations [2]string) (PrivateShiftStatus, error) {
	if ctx == nil || ctx.Err() != nil || lookup == nil || e.Worlds != nil || len(e.installedWorlds) == 0 || !filepath.IsAbs(e.Root) {
		return heldShift()
	}
	s := privateShift{root: filepath.Clean(e.Root), save: filepath.Join(e.Root, "native")}
	id, err := localHandoffDropID(s.root)
	if err != nil || !emptyShiftDir(s.root) {
		return heldShift()
	}
	p, ok := lookup(world)
	if !ok {
		return heldShift()
	}
	s.route = privateRoute{Kind: privateRouteKind, World: world, Program: p.Version, Host: id}
	for i, raw := range locations {
		path, err := e.localHandoffPath(raw)
		if err != nil {
			return heldShift()
		}
		physical, err := localHandoffDropID(path)
		if err != nil || !emptyShiftDir(path) {
			return heldShift()
		}
		s.route.Drops[i] = privateDrop{path, physical}
	}
	if s.openEngine(e, lookup) != nil {
		return heldShift()
	}
	host, err := openLocalReplyDirectory(s.root, id)
	if err != nil {
		return heldShift()
	}
	s.host = host
	defer host.release()
	// Winning the no-replace route publication reserves the only invitation
	// sequence for this root. A missing cut afterward is not another start.
	raw := packReplyMeta(s.route)
	if len(raw) > 64<<10 || ctx.Err() != nil || host.publish(privateRouteName, raw) != nil {
		return heldShift()
	}
	pin, err := s.program.Start(ctx, s.save)
	if err != nil {
		return heldShift()
	}
	return s.issue(ctx, 0, pin, "")
}

func heldShift() (PrivateShiftStatus, error) {
	return PrivateShiftStatus{State: "held_no_reissue"}, errPrivateShift
}

func (s *privateShift) routeDigest() string {
	return replyDigest(privateRouteKind, string(packReplyMeta(s.route)))
}

type privateInvitation struct {
	Kind  string          `json:"kind"`
	Turn  string          `json:"invitation"`
	Frame json.RawMessage `json:"question"`
	Reply string          `json:"reply_format"`
}

const privateChoiceKind = "origin.private-choice/1"
const privateChoiceFormat = `{"choice":"one listed choice"}`

func shiftQuestion(turn string, frame json.RawMessage) ([]byte, error) {
	return json.Marshal(privateInvitation{privateChoiceKind, turn, frame, privateChoiceFormat})
}

func isPrivateInvitation(raw []byte) bool {
	var q privateInvitation
	return replyMeta(raw, &q) && q.Kind == privateChoiceKind && q.Reply == privateChoiceFormat && len(q.Turn) == 48 && object(q.Frame) == nil
}

func (s *privateShift) issue(ctx context.Context, slot int, pin spec.Hash, prior string) (PrivateShiftStatus, error) {
	if ctx.Err() != nil || !s.checkRoute() || !replyDigestValid(string(pin)) {
		return heldShift()
	}
	id, err := localHandoffDropID(s.save)
	if err != nil {
		return heldShift()
	}
	frame, err := s.program.Frame(ctx, s.save, pin, slot)
	if err != nil || object(frame) != nil {
		return heldShift()
	}
	drop := s.route.Drops[slot]
	out, err := openLocalReplyDirectory(drop.Path, drop.Physical)
	if err != nil {
		return heldShift()
	}
	defer out.release()
	if !emptyShiftDir(drop.Path) {
		return heldShift()
	}
	cut := privateCut{Route: s.routeDigest(), Prior: prior, Save: id, Turn: nonce(), Pin: pin}
	public, err := shiftQuestion(cut.Turn, frame)
	if err != nil || len(public) > localQuestionLimit || ctx.Err() != nil {
		return heldShift()
	}
	temp, generation, err := out.stage(append(public, '\n'))
	if err != nil {
		return heldShift()
	}
	defer out.remove(temp)
	cut.Generation = generation
	// Retain both the native pin and the physical file generation outside
	// the save before exposing a single complete question. Never republish.
	if !s.checkRoute() || ctx.Err() != nil || s.host.publish(shiftName(slot, "cut"), packReplyMeta(cut)) != nil ||
		out.rename(temp, localHandoffQuestion) != nil {
		return heldShift()
	}
	return PrivateShiftStatus{State: "waiting", Sealed: slot}, nil
}

// ContinuePrivateShift is the only cold host step. The caller cannot supply
// a role, a pin, a replacement destination or an answer. An absent answer
// keeps the original invitation waiting; no polling process is required.
func (e Engine) ContinuePrivateShift(ctx context.Context, lookup PrivateShiftRegistry) (PrivateShiftStatus, error) {
	if ctx == nil || ctx.Err() != nil || lookup == nil || e.Worlds != nil || len(e.installedWorlds) == 0 || !filepath.IsAbs(e.Root) {
		return heldShift()
	}
	s := privateShift{root: filepath.Clean(e.Root), save: filepath.Join(e.Root, "native")}
	id, err := localHandoffDropID(s.root)
	if err != nil {
		return heldShift()
	}
	host, err := openLocalReplyDirectory(s.root, id)
	if err != nil {
		return heldShift()
	}
	defer host.release()
	s.host = host
	if s.read(privateRouteName, &s.route) != nil || s.route.Kind != privateRouteKind || s.route.Host != id ||
		s.openEngine(e, lookup) != nil {
		return heldShift()
	}
	saveID, err := localHandoffDropID(s.save)
	if err != nil {
		return heldShift()
	}
	var end privateEnd
	endErr := s.read(privateEndName, &end)
	if endErr != nil && !errors.Is(endErr, os.ErrNotExist) {
		return heldShift()
	}
	prior := ""
	for slot := 0; slot < 2; slot++ {
		var cut privateCut
		if s.read(shiftName(slot, "cut"), &cut) != nil || cut.Route != s.routeDigest() || cut.Prior != prior ||
			cut.Save != saveID || cut.Generation == "" || cut.Turn == "" || !replyDigestValid(string(cut.Pin)) {
			return heldShift()
		}
		want := replyDigest(privateRouteKind, string(packReplyMeta(cut)))
		var claim privateClaim
		err := s.read(shiftName(slot, "claim"), &claim)
		if errors.Is(err, os.ErrNotExist) && errors.Is(endErr, os.ErrNotExist) {
			return s.receive(ctx, slot, cut, want)
		}
		if err != nil || claim.Cut != want {
			return heldShift()
		}
		prior = want
		if endErr == nil && end.Claim == want {
			if s.program.Verify(ctx, s.save, end.Pin, cut.Pin, slot+1) != nil {
				return heldShift()
			}
			return PrivateShiftStatus{State: "complete", Sealed: slot + 1}, nil
		}
	}
	return heldShift()
}

func (s *privateShift) receive(ctx context.Context, slot int, cut privateCut, claim string) (PrivateShiftStatus, error) {
	frame, err := s.program.Frame(ctx, s.save, cut.Pin, slot)
	if err != nil {
		return heldShift()
	}
	public, err := shiftQuestion(cut.Turn, frame)
	if err != nil {
		return heldShift()
	}
	d := s.route.Drops[slot]
	question, _, err := readLocalHandoffFileSnapshot(d.Path, localHandoffQuestion, localQuestionLimit+1, true, func(id string) bool { return id == cut.Generation })
	if err != nil || !bytes.Equal(question, append(bytes.Clone(public), '\n')) || !s.checkRoute() {
		return heldShift()
	}
	for _, name := range []string{localReplyResultFile, localReplyRecordedFile} {
		if _, err := os.Lstat(filepath.Join(d.Path, name)); !errors.Is(err, os.ErrNotExist) {
			return heldShift()
		}
	}
	if _, err := os.Lstat(filepath.Join(d.Path, localReplyRequestFile)); errors.Is(err, os.ErrNotExist) {
		state := "waiting"
		if _, err := os.Lstat(filepath.Join(d.Path, localHandoffAnswer)); !errors.Is(err, os.ErrNotExist) {
			state = "reply_incomplete"
		}
		return PrivateShiftStatus{State: state, Sealed: slot}, nil
	} else if err != nil {
		return heldShift()
	}
	// Irreversibly claim this generation before consuming a completed
	// request. Failure or a lost acknowledgement never recreates the offer.
	if ctx.Err() != nil || s.host.publish(shiftName(slot, "claim"), packReplyMeta(privateClaim{claim})) != nil {
		return heldShift()
	}
	r := localHandoffReceipt{drop: d.Path, dropID: d.Physical}
	reply, err := readLocalHandoffAnswer(ctx, d.Path, d.Physical, public, &r)
	if err != nil || r.frozen == nil || object(reply) != nil {
		return heldShift()
	}
	var fields map[string]string
	if json.Unmarshal(reply, &fields) != nil || len(fields) != 1 || fields["choice"] == "" {
		return heldShift()
	}
	sameDelivery := func() bool {
		latest, _, err := readLocalHandoffFileSnapshot(d.Path, localHandoffQuestion, localQuestionLimit+1, true, func(id string) bool { return id == cut.Generation })
		return err == nil && bytes.Equal(latest, question) && sameReplyQuestion(d.Path, d.Physical, question)
	}
	current, err := localHandoffDropID(s.save)
	if err != nil || current != cut.Save || ctx.Err() != nil || !s.checkRoute() || !sameDelivery() {
		return heldShift()
	}
	pin, closed, err := s.program.Seal(ctx, s.save, cut.Pin, slot, frame, fields["choice"])
	if err != nil || pin == cut.Pin || !replyDigestValid(string(pin)) {
		return heldShift()
	}
	var status PrivateShiftStatus
	if closed {
		if s.program.Verify(ctx, s.save, pin, cut.Pin, slot+1) != nil ||
			s.host.publish(privateEndName, packReplyMeta(privateEnd{claim, pin})) != nil {
			return heldShift()
		}
		status = PrivateShiftStatus{State: "complete", Sealed: slot + 1}
	} else {
		if slot != 0 {
			return heldShift()
		}
		status, err = s.issue(ctx, 1, pin, claim)
		if err != nil {
			return heldShift()
		}
	}
	// A pass is a sealed private decision, not an added public timeline step.
	// Do not issue a normal recorded_now receipt or identify the other seat.
	status.ReceiptUnconfirmed = true
	if ctx.Err() == nil && sameDelivery() {
		if latest, ok := r.request(); ok && latest == r.frozen.request {
			if out, err := openLocalReplyDirectory(d.Path, d.Physical); err == nil {
				defer out.release()
				result := localReplyResult(privateSealed, latest.Ref, 0)
				status.ReceiptUnconfirmed = out.publish(localReplyResultFile, packReplyMeta(result)) != nil
			}
		}
	}
	return status, nil
}
