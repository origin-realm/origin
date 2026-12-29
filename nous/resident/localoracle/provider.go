package localoracle

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident/execution"
)

const (
	// A configured executable is read in bounded pieces; nothing about a guest
	// is read beyond this many bytes.
	maxExecutableBytes = 64 << 20
	// A host-owned stop requested after a failed wait is bounded.
	stopTimeout = 5 * time.Second
	// The name this oracle answers to.
	oracleName = "confined-local-guest"
	// The app container profile name bound is 64 characters.
	maxProfileNameBytes = 64
)

var (
	// ErrInvalidConfig means host-owned provider configuration is incomplete or
	// unsafe. It is refused before any installation custody is taken.
	ErrInvalidConfig = errors.New("local oracle: invalid configuration")
	// ErrUnavailable means the confined provider is not in service: it was
	// silenced, never awakened, or its process boundary refused.
	ErrUnavailable = errors.New("local oracle: confined provider is unavailable")
	// ErrSilent means the provider was released from service and admits no
	// communion until another Awaken.
	ErrSilent = errors.New("local oracle: oracle is silent")
)

// Config is the host-owned identity of one confined guest provider: the exact
// executable, the digest of its exact bytes, and the dedicated pre-provisioned
// AppContainer profile name. The guest supplies none of it, and no value here
// is a claim that the profile or the bootstrap has been provisioned.
type Config struct {
	Executable string
	Hash       string
	Profile    string
}

// Identity is what one preflight actually observed: the absolute executable,
// the digest computed from its bytes, the configured profile and the package
// SID that profile derives.
type Identity struct {
	Executable string
	Directory  string
	Hash       string
	Profile    string
	PackageSID string
}

// Receipt is the host-observed operational record of one communion attempt.
// Every field is an observation this host made of its own configuration, its
// own frame and its own child; nothing a guest said populates it, and no raw
// petition bytes or inherited secrets are recorded.
type Receipt struct {
	Executable                  string
	ExecutableHash              string
	Profile                     string
	PackageSID                  string
	PID                         uint32
	RequestBytes                int
	RequestDigest               string
	ResponseBytes               int
	AnswerBytes                 int
	ExitCode                    uint32
	ExitCodeKnown               bool
	Stopped                     bool
	StopReason                  string
	ActiveProcesses             uint32
	InputIncomplete             bool
	CaptureIncomplete           bool
	OutputTruncated             bool
	AppContainer                bool
	LessPrivilegedAppContainer  bool
	CapabilityCount             uint32
	NoChildProcessCreation      bool
	AllowsSecureProcessCreation bool
	JobMember                   bool
	ParentMember                bool
	CleanupRetained             int
	Refusal                     string
}

// guest is the lifecycle owner of one started guest process. The real owner is
// *execution.Worker, whose Job, pipes, capture and stop observations this
// provider reuses unchanged; the interface exists so a trial can answer
// deterministically, and there is no production substitute for it and no
// environment switch that selects one.
type guest interface {
	Wait(context.Context) (execution.Result, error)
	Stop(context.Context) (execution.Result, error)
}

// operations is deliberately private and per-provider: a trial substitutes the
// entropy source or the process boundary without a public fallback.
type operations struct {
	entropy io.Reader
	verify  func(context.Context, Config) (Identity, error)
	start   func(context.Context, execution.ConfinedCommand) (guest, execution.ConfinementEvidence, error)
}

func nativeOperations() operations {
	return operations{entropy: rand.Reader, verify: verifyIdentity, start: startConfined}
}

// Provider is one confined local guest oracle. It owns no world authority: it
// frames the petition the resident adapter already rendered, starts the
// configured executable under the confined launch, admits at most one bounded
// answer frame after confirmed death, and records what it observed.
type Provider struct {
	mutex      sync.Mutex
	config     Config
	operations operations
	identity   Identity
	awake      bool
	silent     bool
	calls      int
	receipts   []Receipt
	retained   []execution.Cleanup
	// live holds guest lifecycles whose death a failed wait plus an
	// unconfirmed stop did not establish: the worker may still be running, so
	// this provider keeps it until a later bounded stop confirms death.
	live []guest
}

// New validates the shape of host-owned configuration. It performs no OS work:
// the identity of the executable and the profile is established by Awaken and
// re-established before every launch.
func New(config Config) (*Provider, error) {
	if err := validateConfig(config); err != nil {
		return nil, err
	}
	return &Provider{config: config, operations: nativeOperations()}, nil
}

func (*Provider) Name() string { return oracleName }

// Awaken runs the preflight the caller must complete before taking installation
// custody: the configured executable is a regular file whose exact bytes hash
// to the configured digest, and the configured profile derives a package SID.
// It creates nothing.
func (provider *Provider) Awaken(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("%w: nil context", ErrInvalidConfig)
	}
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	identity, err := provider.operations.verify(ctx, provider.config)
	if err != nil {
		return err
	}
	provider.identity = identity
	provider.awake = true
	provider.silent = false
	return nil
}

// Commune carries one petition to the guest and answers at most one admissible
// revelation. A refusal never falls back to another provider: the caller's
// held-uncertainty rule decides what a failed provider boundary means.
func (provider *Provider) Commune(ctx context.Context, petition *oracle.Petition) (*oracle.Revelation, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: nil context", ErrInvalidConfig)
	}
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if provider.silent {
		return nil, fmt.Errorf("%w: the guest provider was silenced", ErrSilent)
	}
	if !provider.awake {
		return nil, fmt.Errorf("%w: the guest provider was not awakened", ErrUnavailable)
	}
	// No launch happens while this provider still owes a confirmed death or an
	// original-handle release: custody first, cognition second.
	if retained := provider.retainedCount(); retained != 0 {
		return nil, fmt.Errorf("%w: %d retained cleanup obligations remain", ErrUnavailable, retained)
	}
	payload, err := renderPayload(petition)
	if err != nil {
		return nil, err
	}
	nonce, err := drawNonce(provider.operations.entropy)
	if err != nil {
		return nil, fmt.Errorf("%w: draw the request nonce: %w", ErrInvalidConfig, err)
	}
	frame, err := EncodeRequest(nonce, payload)
	if err != nil {
		return nil, err
	}
	request := Request{Nonce: nonce, Payload: payload}
	// Each actual launch revalidates the host-owned identity, so a replaced
	// executable or an unresolvable profile is refused here and not silently
	// carried forward from the preflight.
	identity, err := provider.operations.verify(ctx, provider.config)
	if err != nil {
		provider.record(refusalReceipt(provider.knownIdentity(identity), request, err, len(provider.retained)))
		return nil, err
	}
	command := execution.ConfinedCommand{
		Command: execution.Command{
			Path: identity.Executable, Directory: identity.Directory,
			Environment: []string{}, Stdin: frame, Limits: execution.ConfinedLimits(),
		},
		PackageSID: identity.PackageSID,
	}
	process, evidence, err := provider.operations.start(ctx, command)
	if err != nil {
		provider.retainLaunchCleanup(err)
		provider.record(refusalReceipt(identity, request, err, len(provider.retained)))
		return nil, err
	}
	provider.calls++
	result, waitErr := process.Wait(ctx)
	if waitErr != nil {
		// Caller cancellation alone is not observed death: the stop below asks
		// for it with a fresh bounded context, and its own failure stays joined
		// with the wait failure rather than replacing it.
		stopped, stopErr := stopGuest(process)
		failure := errors.Join(waitErr, stopErr)
		if !confirmedDeath(stopped) {
			// The worker may still be live. It stays this provider's obligation,
			// and no later communion is admitted until a stop confirms death.
			provider.live = append(provider.live, process)
		}
		receipt := observedReceipt(identity, request, result, evidence)
		if stopped.PID != 0 {
			receipt = observedReceipt(identity, request, stopped, evidence)
		}
		receipt.Refusal = failure.Error()
		receipt.CleanupRetained = provider.retainedCount()
		provider.record(receipt)
		return nil, failure
	}
	answer, err := admitAnswer(result, request, evidence)
	receipt := observedReceipt(identity, request, result, evidence)
	if err != nil {
		receipt.Refusal = err.Error()
		provider.record(receipt)
		return nil, err
	}
	receipt.AnswerBytes = len(answer)
	provider.record(receipt)
	return &oracle.Revelation{Content: string(answer)}, nil
}

// CommuneStream sends one petition and answers one complete fragment or one
// error, exactly as the oracles in this repository already do.
func (provider *Provider) CommuneStream(ctx context.Context, petition *oracle.Petition) (<-chan oracle.Fragment, error) {
	revelation, err := provider.Commune(ctx, petition)
	if err != nil {
		return nil, err
	}
	channel := make(chan oracle.Fragment, 1)
	channel <- oracle.Fragment{Content: revelation.Content, Done: true}
	close(channel)
	return channel, nil
}

// Silence releases the provider from service and retries every retained cleanup
// obligation once with the caller's bounded context. It cannot abandon a child:
// an obligation whose death stays unconfirmed remains retained and its cause is
// returned.
func (provider *Provider) Silence(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("%w: nil context", ErrInvalidConfig)
	}
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	provider.silent = true
	provider.awake = false
	// Confirmation and error are two separate answers. An obligation is released
	// exactly when its completion is confirmed, and its cause is still reported;
	// an obligation whose completion is not confirmed stays owned and forces a
	// non-nil silence, whether or not the attempt also reported an error.
	var failures []error
	retained := provider.retained[:0]
	for _, cleanup := range provider.retained {
		status, err := cleanup.Retry(ctx)
		if !status.Confirmed {
			retained = append(retained, cleanup)
		}
		switch {
		case err != nil:
			failures = append(failures, err)
		case !status.Confirmed:
			failures = append(failures, fmt.Errorf("%w: an original-handle cleanup remains unreleased", ErrUnavailable))
		}
	}
	provider.retained = retained
	live := provider.live[:0]
	for _, process := range provider.live {
		stopped, err := stopGuest(process)
		if confirmedDeath(stopped) {
			// The worker is dead and the Job is empty: the obligation is over,
			// and a refusal the stop still reported stays in the answer.
			if err != nil {
				failures = append(failures, err)
			}
			continue
		}
		live = append(live, process)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		// A stop that answered without an error but without a confirmed death is
		// still an unconfirmed obligation, and silence must say so rather than
		// report a release it did not observe.
		failures = append(failures, fmt.Errorf("%w: guest death remains unconfirmed", ErrUnavailable))
	}
	provider.live = live
	return errors.Join(failures...)
}

// Calls answers how many launches this provider actually started. It counts
// host-observed Commune boundaries, never a guest declaration.
func (provider *Provider) Calls() int {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	return provider.calls
}

// Receipts answers an owned copy of every operational record this provider made.
func (provider *Provider) Receipts() []Receipt {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	return append([]Receipt(nil), provider.receipts...)
}

// Cleanups answers the original-handle cleanup obligations this provider still
// retains after an unconfirmed launch cleanup.
func (provider *Provider) Cleanups() []execution.Cleanup {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	return append([]execution.Cleanup(nil), provider.retained...)
}

// LiveGuests answers how many guest lifecycles this provider still owes a
// confirmed death.
func (provider *Provider) LiveGuests() int {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	return len(provider.live)
}

// Retained answers every cleanup obligation this provider still holds: original
// launch handles that were not released, and guest lifecycles whose death was
// not confirmed.
func (provider *Provider) Retained() int {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	return provider.retainedCount()
}

func (provider *Provider) retainedCount() int { return len(provider.retained) + len(provider.live) }

// confirmedDeath reports whether a stop result proves the guest is dead: the
// root is signaled and the private Job reports no active process.
func confirmedDeath(result execution.Result) bool {
	return result.Stopped && result.Accounting.ActiveProcesses == 0
}

// knownIdentity answers the identity this attempt observed, falling back to the
// one the preflight established so a revalidation refusal still records which
// host-owned executable and profile it refused.
func (provider *Provider) knownIdentity(fresh Identity) Identity {
	if fresh.Executable != "" {
		return fresh
	}
	return provider.identity
}

func (provider *Provider) record(receipt Receipt) {
	provider.receipts = append(provider.receipts, receipt)
}

// retainLaunchCleanup keeps an unconfirmed launch cleanup obligation, so the
// original handles stay discoverable through this provider instead of being
// discarded with the error value.
func (provider *Provider) retainLaunchCleanup(err error) {
	var launch *execution.LaunchError
	if errors.As(err, &launch) && launch.Cleanup != nil {
		provider.retained = append(provider.retained, launch.Cleanup)
	}
}

// renderPayload owns the petition input and renders exactly the bytes the
// digest covers. A petition carrying metadata or any shape other than the
// adapter's own two utterances is refused: this adapter is resident-only, and
// a wider petition would be a channel the host never wrote.
func renderPayload(petition *oracle.Petition) ([]byte, error) {
	if petition == nil {
		return nil, fmt.Errorf("%w: petition is nil", ErrProtocol)
	}
	if len(petition.Metadata) != 0 {
		return nil, fmt.Errorf("%w: petition metadata is not admissible", ErrProtocol)
	}
	if len(petition.Dialogue) != 2 {
		return nil, fmt.Errorf("%w: petition carries %d utterances, want the adapter's two", ErrProtocol, len(petition.Dialogue))
	}
	if petition.Dialogue[0].Voice != oracle.VoiceSystem || petition.Dialogue[1].Voice != oracle.VoiceSoul {
		return nil, fmt.Errorf("%w: petition speakers are not the adapter's own", ErrProtocol)
	}
	if petition.MaxTokens < 0 {
		return nil, fmt.Errorf("%w: petition asks for %d tokens", ErrProtocol, petition.MaxTokens)
	}
	owned := oracle.Petition{
		Dialogue:    append([]oracle.Utterance(nil), petition.Dialogue...),
		Temperature: petition.Temperature,
		MaxTokens:   petition.MaxTokens,
	}
	payload, err := json.Marshal(owned)
	if err != nil {
		return nil, fmt.Errorf("%w: render petition: %w", ErrProtocol, err)
	}
	if len(payload) > maxPayloadBytes {
		return nil, fmt.Errorf("%w: petition is %d bytes, limit %d", ErrProtocol, len(payload), maxPayloadBytes)
	}
	return payload, nil
}

// admitAnswer refuses anything short of a confirmed, complete, bounded guest
// answer: a known zero exit, signaled death with an empty Job, complete stdin
// delivery and capture, no truncation or limit stop, and confinement evidence
// from the actual child.
func admitAnswer(result execution.Result, request Request, evidence execution.ConfinementEvidence) ([]byte, error) {
	switch {
	case evidence.PackageSID == "":
		return nil, fmt.Errorf("%w: the launch carries no confinement evidence", ErrProtocol)
	case !result.ExitCodeKnown:
		return nil, fmt.Errorf("%w: guest exit status is unknown", ErrProtocol)
	case result.ExitCode != 0:
		return nil, fmt.Errorf("%w: guest exited %d", ErrProtocol, result.ExitCode)
	case !result.Stopped || result.Accounting.ActiveProcesses != 0:
		return nil, fmt.Errorf("%w: guest death is unconfirmed (stopped=%t active=%d)", ErrProtocol, result.Stopped, result.Accounting.ActiveProcesses)
	case result.StopReason != execution.StopExited:
		return nil, fmt.Errorf("%w: guest stopped for %q rather than a known exit", ErrProtocol, result.StopReason)
	case result.InputIncomplete:
		return nil, fmt.Errorf("%w: the request was not delivered whole", ErrProtocol)
	case result.CaptureIncomplete:
		return nil, fmt.Errorf("%w: guest capture is incomplete", ErrProtocol)
	case result.OutputTruncated:
		return nil, fmt.Errorf("%w: guest output exceeded its bound", ErrProtocol)
	}
	return DecodeResponse(result.Stdout, request)
}

// stopGuest requests termination with a fresh bounded context and answers what
// the stop itself observed.
func stopGuest(process guest) (execution.Result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), stopTimeout)
	defer cancel()
	return process.Stop(ctx)
}

func drawNonce(entropy io.Reader) ([nonceBytes]byte, error) {
	var nonce [nonceBytes]byte
	if entropy == nil {
		return nonce, errors.New("no entropy source")
	}
	if _, err := io.ReadFull(entropy, nonce[:]); err != nil {
		return nonce, err
	}
	return nonce, nil
}

func validateConfig(config Config) error {
	if !filepath.IsAbs(config.Executable) || !strings.EqualFold(filepath.Ext(config.Executable), ".exe") || strings.ContainsRune(config.Executable, 0) {
		return fmt.Errorf("%w: executable %q must be an absolute .exe path", ErrInvalidConfig, config.Executable)
	}
	if len(config.Hash) != 64 || strings.ToLower(config.Hash) != config.Hash {
		return fmt.Errorf("%w: hash %q must be 64 lowercase hexadecimal characters", ErrInvalidConfig, config.Hash)
	}
	if _, err := hex.DecodeString(config.Hash); err != nil {
		return fmt.Errorf("%w: hash %q is not hexadecimal", ErrInvalidConfig, config.Hash)
	}
	if config.Profile == "" || len(config.Profile) > maxProfileNameBytes || strings.Contains(config.Profile, `\`) || strings.ContainsRune(config.Profile, 0) {
		return fmt.Errorf("%w: app container profile name %q", ErrInvalidConfig, config.Profile)
	}
	return nil
}

// verifyIdentity is the preflight every launch repeats. It reads files and
// derives an identity; it creates, changes or deletes nothing, and it is not a
// claim that the profile has been provisioned.
func verifyIdentity(ctx context.Context, config Config) (Identity, error) {
	if err := ctx.Err(); err != nil {
		return Identity{}, err
	}
	if err := validateConfig(config); err != nil {
		return Identity{}, err
	}
	info, err := os.Lstat(config.Executable)
	if err != nil {
		return Identity{}, fmt.Errorf("%w: executable: %w", ErrInvalidConfig, err)
	}
	if !info.Mode().IsRegular() {
		return Identity{}, fmt.Errorf("%w: %s is not a regular file", ErrInvalidConfig, config.Executable)
	}
	if info.Size() > maxExecutableBytes {
		return Identity{}, fmt.Errorf("%w: %s is %d bytes", ErrInvalidConfig, config.Executable, info.Size())
	}
	digest, err := hashFile(ctx, config.Executable)
	if err != nil {
		return Identity{}, err
	}
	if digest != config.Hash {
		return Identity{}, fmt.Errorf("%w: %s hashes to %s, not the configured %s", ErrInvalidConfig, config.Executable, digest, config.Hash)
	}
	packageSID, err := execution.PackageSID(config.Profile)
	if err != nil {
		return Identity{}, err
	}
	return Identity{Executable: config.Executable, Directory: filepath.Dir(config.Executable), Hash: digest, Profile: config.Profile, PackageSID: packageSID}, nil
}

// hashFile reads the exact executable bytes under the caller's context and
// answers their lowercase hexadecimal digest. A read failure and a release
// failure are both kept.
func hashFile(ctx context.Context, path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("%w: executable: %w", ErrInvalidConfig, err)
	}
	digest := sha256.New()
	buffer := make([]byte, 64<<10)
	var readErr error
	for {
		if err := ctx.Err(); err != nil {
			readErr = err
			break
		}
		count, err := file.Read(buffer)
		if count > 0 {
			digest.Write(buffer[:count])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			readErr = fmt.Errorf("%w: read executable: %w", ErrInvalidConfig, err)
			break
		}
	}
	closeErr := file.Close()
	if readErr != nil {
		return "", errors.Join(readErr, closeErr)
	}
	if closeErr != nil {
		return "", fmt.Errorf("%w: release executable: %w", ErrInvalidConfig, closeErr)
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// startConfined is the production process boundary: the real reusable Worker
// owner, launched through the confined entry. It is the only implementation
// that ever runs outside a trial.
func startConfined(ctx context.Context, command execution.ConfinedCommand) (guest, execution.ConfinementEvidence, error) {
	worker, evidence, err := execution.StartConfined(ctx, command)
	if err != nil {
		return nil, evidence, err
	}
	if worker == nil {
		return nil, evidence, errors.New("confined launch answered no lifecycle owner")
	}
	return worker, evidence, nil
}

func refusalReceipt(identity Identity, request Request, err error, retained int) Receipt {
	digest := request.Digest()
	return Receipt{
		Executable: identity.Executable, ExecutableHash: identity.Hash, Profile: identity.Profile, PackageSID: identity.PackageSID,
		RequestBytes: len(request.Payload), RequestDigest: hex.EncodeToString(digest[:]), CleanupRetained: retained, Refusal: err.Error(),
	}
}

func observedReceipt(identity Identity, request Request, result execution.Result, evidence execution.ConfinementEvidence) Receipt {
	digest := request.Digest()
	return Receipt{
		Executable: identity.Executable, ExecutableHash: identity.Hash, Profile: identity.Profile, PackageSID: identity.PackageSID,
		PID: result.PID, RequestBytes: len(request.Payload), RequestDigest: hex.EncodeToString(digest[:]),
		ResponseBytes: len(result.Stdout), ExitCode: result.ExitCode, ExitCodeKnown: result.ExitCodeKnown, Stopped: result.Stopped,
		StopReason: string(result.StopReason), ActiveProcesses: result.Accounting.ActiveProcesses,
		InputIncomplete: result.InputIncomplete, CaptureIncomplete: result.CaptureIncomplete, OutputTruncated: result.OutputTruncated,
		AppContainer: evidence.AppContainer, LessPrivilegedAppContainer: evidence.LessPrivilegedAppContainer, CapabilityCount: evidence.CapabilityCount,
		NoChildProcessCreation: evidence.NoChildProcessCreation, AllowsSecureProcessCreation: evidence.AllowsSecureProcessCreation,
		JobMember: evidence.JobMember, ParentMember: evidence.ParentMember,
	}
}
