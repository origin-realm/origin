package earth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/checkpoint"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/ocean"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
)

type V3ClockOptions struct {
	CapsuleDirectory string
	CapsuleEvery     int    // Zero retains the legacy behavior: seal every day.
	StateWitnessFile string // Optional lossless recording of the opened and acknowledged states.
	Prepared         func(path, sha256 string) error
	Published        func(path, sha256 string)
	PublicationHook  checkpoint.ClockPublicationHook
}

type V3ClockDay struct {
	Day           int                  `json:"day"`
	EpochID       string               `json:"epoch_id"`
	ElapsedUS     string               `json:"t_us"`
	StateSHA256   string               `json:"state_sha256"`
	Cut           chronos.PrefixAnchor `json:"cut"`
	Receipt       model.DayReceipt     `json:"receipt"`
	ReceiptSHA256 string               `json:"receipt_sha256"`
	Carries       V3ClockCarries       `json:"carries"`
	Process       V3ClockProcessCut    `json:"process_cut"`
	Stocks        V3ClockStockWitness  `json:"stocks"`
	CapsuleSHA256 string               `json:"capsule_sha256,omitempty"`
}

type V3ClockRun struct {
	ClockBasis             string         `json:"clock_basis"`
	Binding                v3ClockBinding `json:"binding"`
	JournalMode            string         `json:"journal_mode"`
	OpeningInitializations int            `json:"opening_initializations"`
	HistoricalPhysicsSteps int            `json:"historical_physics_steps"`
	CompactPrefixDays      int            `json:"compact_prefix_days"`
	FirstPredecessor       *int           `json:"first_predecessor,omitempty"`
	AdvancedPhysicsSteps   int            `json:"advanced_physics_steps"`
	Days                   []V3ClockDay   `json:"days"`
}

// AdvanceV3Clock runs the regular V3-C-stable daily operator from a closed D0.
// It differs only in its publication: compact cut evidence and optional
// capsules rather than the regular film and year diagnostics.
func (r Runner) AdvanceV3Clock(ctx context.Context, until int, options V3ClockOptions) (V3ClockRun, error) {
	if until < 1 || until > v3ALimitDays {
		return V3ClockRun{}, fmt.Errorf("earth clock: requested day out of range")
	}
	s, out, binding, err := r.openV3ClockCold()
	if err != nil {
		return V3ClockRun{}, err
	}
	return s.advanceV3Clock(ctx, out, until, binding, nil, options)
}

// ResumeV3Clock opens only the independently pinned capsule and locked
// static materials. It writes a separate archive and cannot advance or
// recover the capsule's source archive.
func (r Runner) ResumeV3Clock(ctx context.Context, static, path, pin string, until int, options V3ClockOptions) (V3ClockRun, error) {
	body, err := checkpoint.ReadV3(path, pin)
	if err != nil {
		return V3ClockRun{}, err
	}
	capsule, state, err := decodeV3ClockCapsule(body)
	if err != nil {
		return V3ClockRun{}, err
	}
	version := capsule.Binding.openingVersion()
	if filepath.Base(path) != checkpoint.ClockPath("", capsule.PhysicalDay) {
		return V3ClockRun{}, fmt.Errorf("earth clock: use only the published day capsule filename")
	}
	if until <= capsule.PhysicalDay || until > v3ALimitDays || static == "" || r.JointMask != "" {
		return V3ClockRun{}, fmt.Errorf("earth clock: require a later day, locked static materials and no substituted geometry")
	}
	out, err := r.resolveOutput()
	if err != nil {
		return V3ClockRun{}, err
	}
	p, physicsSHA, err := readV3StableParameters(static)
	if err != nil {
		return V3ClockRun{}, err
	}
	if err := checkV3ClockProfile(p); err != nil {
		return V3ClockRun{}, err
	}
	if p.InitialStateSHA != capsule.Binding.InitialStateSHA || physicsSHA != capsule.Binding.PhysicsSHA {
		return V3ClockRun{}, fmt.Errorf("earth clock: archive physics or opening differs from the pinned capsule")
	}
	dirs := v3ArchiveDirs(static)
	input, err := ocean.LoadWithMask(dirs.Climate, dirs.Joint)
	if err != nil {
		return V3ClockRun{}, err
	}
	if sourceIdentity(input).InputSHA256 != capsule.Binding.Material.InputSHA256 {
		return V3ClockRun{}, fmt.Errorf("earth clock: locked input manifest and joint mask differ from the pinned capsule")
	}
	if _, _, err := readV3ClockOpeningLedger(static, p, capsule); err != nil {
		return V3ClockRun{}, err
	}
	if err := checkV3ClockOpening(static, p, capsule.Binding.Material.InputSHA256, version); err != nil {
		return V3ClockRun{}, err
	}
	if err := ctx.Err(); err != nil {
		return V3ClockRun{}, err
	}
	if err := os.Mkdir(out, 0700); err != nil {
		return V3ClockRun{}, fmt.Errorf("earth clock: create a new archive: %w", err)
	}
	if err := copyV3ClockStatic(static, out, input, p); err != nil {
		return V3ClockRun{}, err
	}
	// Use the archive-local copy so the writer and later replay see the
	// same pinned materials, even if a source changes during the copy.
	p, physicsSHA, err = readV3StableParameters(out)
	if err != nil {
		return V3ClockRun{}, err
	}
	if err := checkV3ClockProfile(p); err != nil {
		return V3ClockRun{}, err
	}
	m, err := loadV3Materials(v3ArchiveDirs(out))
	if err != nil {
		return V3ClockRun{}, err
	}
	sealed, physicalD0SHA, err := readV3ClockOpeningLedger(out, p, capsule)
	if err != nil {
		return V3ClockRun{}, err
	}
	binding, err := v3ClockBind(m, p, physicsSHA, sealed.digest, version)
	if err != nil {
		return V3ClockRun{}, err
	}
	if binding != capsule.Binding {
		return V3ClockRun{}, fmt.Errorf("earth clock: static material, grid, solar, physics, opening or carry identity differs")
	}
	if err := checkV3ClockOpening(out, p, m.identity.InputSHA256, version); err != nil {
		return V3ClockRun{}, err
	}
	b, err := loadV3BINMBirth(filepath.Join(out, v3BBirthDirectory), m.input.Grid)
	if err != nil {
		return V3ClockRun{}, err
	}
	restored := v3ClockRestore{state: state, genesis: capsule.Native.Initial,
		receipt: capsule.Native.Days[capsule.PhysicalDay-1], lgm: sealed,
		physicalD0SHA: physicalD0SHA, openingSchema: version.openingSchema}
	s, err := bindV3Stable(m, p, physicsSHA, b, nil, filepath.Join(out, v3StableDrainageDir), nil, &restored)
	if err != nil {
		return V3ClockRun{}, err
	}
	if err := installV3ClockBooks(out, capsule.Books); err != nil {
		return V3ClockRun{}, err
	}
	return s.advanceV3Clock(ctx, out, until, binding, &capsule.Native, options)
}

func (r Runner) openV3ClockCold() (*v3FalloutClock, string, v3ClockBinding, error) {
	out, err := r.resolveOutput()
	if err != nil {
		return nil, "", v3ClockBinding{}, err
	}
	p, parameterSHA, err := readV3StableParameters(out)
	if err != nil {
		return nil, "", v3ClockBinding{}, err
	}
	if err := checkV3ClockProfile(p); err != nil {
		return nil, "", v3ClockBinding{}, err
	}
	version, err := readV3ClockOpeningVersion(out, p, p.Atmosphere.InheritedB.InheritedA.Material.InputSHA256)
	if err != nil {
		return nil, "", v3ClockBinding{}, err
	}
	s, _, err := r.openV3Stable()
	if err != nil {
		return nil, "", v3ClockBinding{}, err
	}
	if s.parameterSHA != parameterSHA {
		return nil, "", v3ClockBinding{}, fmt.Errorf("earth clock: archive physics changed during opening")
	}
	binding, err := v3ClockBind(s.core.materials, s.stable.profile, s.parameterSHA, s.stable.lgm.digest, version)
	return s, out, binding, err
}

func (s *v3FalloutClock) advanceV3Clock(ctx context.Context, out string, until int, binding v3ClockBinding, prefix *native.History, options V3ClockOptions) (V3ClockRun, error) {
	var states *v3ClockEvidenceFile
	if options.StateWitnessFile != "" {
		var err error
		states, err = newV3ClockEvidenceFile(options.StateWitnessFile, out)
		if err != nil {
			return V3ClockRun{}, err
		}
		defer states.close()
	}
	version := binding.openingVersion()
	result := V3ClockRun{ClockBasis: version.basis, Binding: binding, JournalMode: "physical"}
	from := s.receipt.Day
	if prefix == nil {
		result.OpeningInitializations = 1
	} else {
		result.JournalMode = "pinned-compact-prefix-and-physical-suffix"
	}
	r := s.native(out)
	folded := make(map[int]bool)
	r.Step = func(previous model.DayReceipt, day int) (model.DayReceipt, error) {
		if prefix != nil && day <= from {
			prior := prefix.Initial
			if day > 1 {
				prior = prefix.Days[day-2]
			}
			if day < 1 || !v3StableSameReceipt(previous, prior) {
				return model.DayReceipt{}, fmt.Errorf("earth clock: pinned compact predecessor differs at D%d", day)
			}
			folded[day] = true
			return prefix.Days[day-1], nil
		}
		if day > s.receipt.Day && !v3StableSameReceipt(previous, s.receipt) {
			return model.DayReceipt{}, fmt.Errorf("earth clock: D%d native predecessor differs from physical cut", day)
		}
		return s.step(previous, day)
	}
	s.observe = func(_ cloudfallout.DayResult, _ model.DayReceipt) {
		if result.FirstPredecessor == nil {
			day := s.receipt.Day
			result.FirstPredecessor = &day
		}
		result.AdvancedPhysicsSteps++
	}
	defer func() { s.observe = nil }()
	var history native.History
	_, err := r.Pace(ctx, from, until, time.Nanosecond, native.PaceHooks{
		Opened: func(h native.History) error {
			if prefix != nil {
				want, err := json.Marshal(prefix)
				if err != nil {
					return err
				}
				got, err := json.Marshal(h)
				if err != nil || !bytes.Equal(want, got) || len(folded) != from {
					return fmt.Errorf("earth clock: installed native ACK history differs from pinned prefix")
				}
			}
			history = h
			result.CompactPrefixDays = len(folded)
			cut, err := v3ClockDay(s.current, s.receipt, h.Head)
			if err == nil {
				result.Days = append(result.Days, cut)
				err = states.state(s.current)
			}
			return err
		},
		Committed: func(receipt model.DayReceipt, cut chronos.PrefixAnchor) error {
			if !v3StableSameReceipt(receipt, s.receipt) {
				return fmt.Errorf("earth clock: D%d ACK does not match the actual closing state", receipt.Day)
			}
			history.Days = append(history.Days, receipt)
			history.Cuts = append(history.Cuts, cut)
			history.Head = cut
			witness, err := v3ClockDay(s.current, receipt, cut)
			if err != nil {
				return err
			}
			if options.CapsuleDirectory != "" && (options.CapsuleEvery <= 1 || receipt.Day == until || receipt.Day%options.CapsuleEvery == 0) {
				books, err := collectV3ClockBooks(out)
				if err != nil {
					return err
				}
				capsule := v3ClockCapsule{Schema: version.capsuleSchema, EpochID: witness.EpochID, ElapsedUS: witness.ElapsedUS,
					ClockBasis: version.basis, PhysicalDay: receipt.Day, Process: witness.Process, Binding: binding, Native: history, Books: books,
					State: encodeV3ClockState(s.current)}
				body, err := json.Marshal(capsule)
				if err != nil {
					return err
				}
				pin, err := checkpoint.WriteV3(options.CapsuleDirectory, receipt.Day, body, options.Prepared, options.PublicationHook)
				if err != nil {
					return fmt.Errorf("earth clock: D%d native ACK is intact; capsule did not confirm publication: %w", receipt.Day, err)
				}
				witness.CapsuleSHA256 = pin
				if options.Published != nil {
					options.Published(checkpoint.ClockPath(options.CapsuleDirectory, receipt.Day), pin)
				}
			}
			result.Days = append(result.Days, witness)
			return states.state(s.current)
		},
	})
	if err != nil {
		return result, err
	}
	return result, states.publish()
}

// ReplayV3Clock verifies both native books via the original full D0 physics.
// This does not use an Earth clock capsule or the compact-receipt shortcut.
func (r Runner) ReplayV3Clock() (V3ClockRun, error) {
	return r.replayV3Clock(nil)
}

func (r Runner) replayV3Clock(recorder *v3SeaLedger) (V3ClockRun, error) {
	s, out, binding, err := r.openV3ClockCold()
	if err != nil {
		return V3ClockRun{}, err
	}
	result := V3ClockRun{ClockBasis: binding.openingVersion().basis, Binding: binding, JournalMode: "independent-full-physical-replay", OpeningInitializations: 1}
	if recorder != nil {
		if err := recorder.bind(s, out); err != nil {
			return V3ClockRun{}, err
		}
	}
	s.observe = func(step cloudfallout.DayResult, receipt model.DayReceipt) {
		result.HistoricalPhysicsSteps++
		if recorder != nil {
			recorder.stage(step, receipt)
		}
	}
	appendDay := func(receipt model.DayReceipt, cut chronos.PrefixAnchor) error {
		witness, err := v3ClockDay(s.current, receipt, cut)
		if err == nil {
			result.Days = append(result.Days, witness)
			if recorder != nil {
				err = recorder.ack(witness)
			}
		}
		return err
	}
	_, err = s.native(out).VerifyDiagnostics(native.ReplayDiagnostics{
		Open: func(h native.History) error {
			if recorder != nil {
				if err := recorder.open(h); err != nil {
					return err
				}
			}
			return appendDay(h.Initial, h.Cuts[0])
		},
		Day: appendDay,
	})
	if err != nil {
		return V3ClockRun{}, err
	}
	return result, nil
}
