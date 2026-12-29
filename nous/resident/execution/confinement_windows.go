//go:build windows && (amd64 || arm64)

package execution

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// A confined launch is the same private-Job lifecycle as Start with two
// differences that must not be confused with it: the child is created as an
// AppContainer process (LPAC when the profile opts out of All Application
// Packages) with the private Job assigned by creation, and it is read back —
// actual token, actual child-process policy, actual Job limits — before its
// first thread is resumed. Nothing here is a claim that this host has run such
// a launch; attribute construction alone confines nothing.
//
// Constants below come from the official headers and the documented launch
// recipe. Attribute keys are ProcThreadAttributeValue(Number, Thread, Input,
// Additive) over PROC_THREAD_ATTRIBUTE_NUM in WinBase.h: SecurityCapabilities
// is 9, JobList is 13, ChildProcessPolicy is 14, AllApplicationPackagesPolicy
// is 15, and each carries the input bit 0x00020000.
const (
	attributeSecurityCapabilities         = 0x00020009
	attributeJobList                      = 0x0002000d
	attributeChildProcessPolicy           = 0x0002000e
	attributeAllApplicationPackagesPolicy = 0x0002000f

	// WinBase.h defines both creation values; each is a DWORD the matching
	// attribute points to.
	processCreationChildProcessRestricted       = 0x00000001
	processCreationAllApplicationPackagesOptOut = 0x00000001

	// Five attributes are requested: the inherited handle allowlist, the app
	// container security capabilities, the LPAC opt-out, the private Job list,
	// and the restricted child-process policy.
	confinedAttributeCount = 5

	// TOKEN_INFORMATION_CLASS enumerators in winnt.h, counted from TokenUser
	// = 1: TokenIsAppContainer = 29, TokenCapabilities = 30,
	// TokenAppContainerSid = 31, TokenIsLessPrivilegedAppContainer = 46.
	tokenIsAppContainer               = 29
	tokenCapabilities                 = 30
	tokenAppContainerSid              = 31
	tokenIsLessPrivilegedAppContainer = 46

	// TOKEN_QUERY is the only access the readback asks for.
	tokenQuery = 0x0008

	// No token answer this adapter will allocate is larger than this.
	maxTokenInformationBytes = 64 << 10
	// PROCESS_MITIGATION_POLICY enumerators in winnt.h, counted from
	// ProcessDEPPolicy = 0: ProcessChildProcessPolicy = 13. The policy's
	// structure bit fields are NoChildProcessCreation = bit 0,
	// AuditNoChildProcessCreation = bit 1, AllowSecureProcessCreation = bit 2,
	// the rest reserved.
	processChildProcessPolicy   = 13
	processChildNoChildCreation = 1 << 0
	processChildAuditNoChild    = 1 << 1
	processChildAllowSecure     = 1 << 2

	// TOKEN_GROUPS is a DWORD count followed by SID_AND_ATTRIBUTES entries; one
	// entry is a pointer plus a DWORD attributes field, padded to 16 bytes on
	// the 64-bit targets this backend is built for.
	tokenSIDAndAttributesBytes = 16

	// A SID is a revision byte, a subauthority count, a six-byte identifier
	// authority and the subauthorities, and SECURITY_MAX_SID_SIZE in winnt.h is
	// 68 bytes with at most 15 subauthorities. These bounds are what make a SID
	// read from a token-information answer safe to interpret.
	sidRevision          = 1
	sidHeaderBytes       = 8
	maxSIDSubAuthorities = 15
	maxSIDBytes          = 68

	// An app container package SID is derived under the app container
	// authority. Any other principal would not be an app container at all.
	appContainerSIDPrefix = "S-1-15-2-"

	// WinBase.h fixes the app container profile name bound at 64 characters.
	maxProfileNameBytes = 64
)

var (
	userenvDLL     = syscall.NewLazyDLL("userenv.dll")
	advapiDLL      = syscall.NewLazyDLL("advapi32.dll")
	deriveSIDProc  = userenvDLL.NewProc("DeriveAppContainerSidFromAppContainerName")
	freeSIDProc    = advapiDLL.NewProc("FreeSid")
	mitigationProc = kernelDLL.NewProc("GetProcessMitigationPolicy")
)

// securityCapabilities is SECURITY_CAPABILITIES: the package SID, the optional
// capability array and its count, and a reserved field that must be zero. A
// confined guest is admitted with no capability at all.
type securityCapabilities struct {
	AppContainerSid *syscall.SID
	Capabilities    *byte
	CapabilityCount uint32
	Reserved        uint32
}

// confinedAttributes keeps every buffer one confined attribute list points to.
// The list stores raw pointers, so these values must stay live until the list
// is deleted — not merely until the creation call returns.
type confinedAttributes struct {
	sid         *syscall.SID
	handles     []syscall.Handle
	security    securityCapabilities
	jobs        [1]syscall.Handle
	packages    uint32
	childPolicy uint32
}

// confinementRequest is one confined launch's resolved identity and the native
// queries its readback uses.
type confinementRequest struct {
	sid        *syscall.SID
	operations confinementOperations
}

// confinementCreation is the exact creation call a confined launch makes. A
// trial substitutes create to observe the attribute values and answer without
// an AppContainer process; the native implementation hands the extended
// startup information to Windows. job is the private Job the attribute list
// already carries: the native path needs it only inside the list, and a
// substitution that creates the child another way uses it to arrange the same
// containment before the host's own membership check runs.
type confinementCreation struct {
	application *uint16
	line        []uint16
	directory   *uint16
	environment *uint16
	flags       uint32
	startup     startupInformation
}

// confinementOperations is deliberately private and per-launch, like
// launchOperations: a trial can observe or fail one native step without a
// process-global hook, an environment switch or a public fallback.
type confinementOperations struct {
	launchOperations
	initialize func(count uint32) ([]byte, error)
	update     func(list []byte, attribute uintptr, value unsafe.Pointer, size uintptr) error
	create     func(job syscall.Handle, request confinementCreation) (syscall.ProcessInformation, error)
	token      func(token syscall.Handle, class uint32) ([]byte, error)
	policy     func(process syscall.Handle, policy int32) (uint32, error)
	closeToken func(token syscall.Token) error
	limits     func(job syscall.Handle, limits Limits) error
	// discard deletes the initialized attribute list. It is a seam of its own so
	// a trial can wrap the real native deletion and see the list's value owner
	// still reachable at that boundary, instead of replacing deletion.
	discard func(list *attributeList)
}

// childTokenEvidence is the actual primary token of one created child, read
// with TOKEN_QUERY before that child is allowed to run.
type childTokenEvidence struct {
	appContainer   bool
	lessPrivileged bool
	packageSID     string
	capabilities   uint32
}

// processPolicyEvidence is the actual child-process mitigation policy of one
// created child.
type processPolicyEvidence struct {
	restricted   bool
	allowsSecure bool
}

func confinedNativeOperations() confinementOperations {
	operations := nativeOperations()
	operations.supported = requireConfinementAPIs
	return confinementOperations{
		launchOperations: operations,
		initialize:       initializeAttributes,
		update:           updateThreadAttribute,
		create:           createConfinedProcess,
		token:            nativeTokenInformation,
		policy:           nativeProcessPolicy,
		closeToken:       closeChildToken,
		limits:           readBackJobLimits,
		discard:          deleteAttributes,
	}
}

// closeChildToken releases one token handle this process opened. It is a seam
// of its own so a trial can fail the release deterministically.
func closeChildToken(token syscall.Token) error { return token.Close() }

func requireConfinementAPIs() error {
	if err := requireAPIs(); err != nil {
		return err
	}
	for _, procedure := range []*syscall.LazyProc{deriveSIDProc, freeSIDProc, mitigationProc} {
		if err := procedure.Find(); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrUnsupported, procedure.Name, err)
		}
	}
	return nil
}

// PackageSID answers the canonical text of the package SID a named AppContainer
// profile derives. It is a read-only resolution: no profile is created, deleted
// or modified, and a name the system will not derive is refused. Derivation
// proves the identity, not that the profile has been provisioned.
func PackageSID(profile string) (string, error) {
	if profile == "" || len(profile) > maxProfileNameBytes || strings.ContainsRune(profile, 0) || strings.Contains(profile, `\`) {
		return "", fmt.Errorf("%w: app container profile name %q", ErrConfinement, profile)
	}
	if err := requireConfinementAPIs(); err != nil {
		return "", err
	}
	sid, err := derivePackageSID(profile)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrConfinement, err)
	}
	text, err := sid.String()
	if err != nil {
		return "", fmt.Errorf("%w: read the derived package SID: %w", ErrConfinement, err)
	}
	if !strings.HasPrefix(text, appContainerSIDPrefix) {
		return "", fmt.Errorf("%w: profile %q did not derive an app container package SID", ErrConfinement, profile)
	}
	return text, nil
}

// StartConfined creates one AppContainer child of the dedicated profile, with
// the private Job assigned by creation, and answers only after the actual child
// token, child-process policy and Job limits have been read back and the first
// thread has been resumed. Refusal at any earlier stage terminates the
// suspended child and keeps the ordinary cleanup custody rules.
func StartConfined(ctx context.Context, command ConfinedCommand) (*Worker, ConfinementEvidence, error) {
	if ctx == nil {
		return nil, ConfinementEvidence{}, fmt.Errorf("%w: nil context", ErrInvalidCommand)
	}
	if err := ctx.Err(); err != nil {
		return nil, ConfinementEvidence{}, err
	}
	sid, err := confinementSID(command.PackageSID)
	if err != nil {
		return nil, ConfinementEvidence{}, err
	}
	operations := confinedNativeOperations()
	return startCommand(ctx, command.Command, operations.launchOperations, &confinementRequest{sid: sid, operations: operations})
}

// confinementSID parses the canonical text of the package SID a confined child
// must receive. A SID outside the app container authority is refused before any
// process work: a launch with any other principal could not be an AppContainer.
func confinementSID(text string) (*syscall.SID, error) {
	sid, err := syscall.StringToSid(text)
	if err != nil {
		return nil, fmt.Errorf("%w: package SID %q: %w", ErrConfinement, text, err)
	}
	canonical, err := sid.String()
	if err != nil {
		return nil, fmt.Errorf("%w: package SID %q: %w", ErrConfinement, text, err)
	}
	if !strings.HasPrefix(canonical, appContainerSIDPrefix) {
		return nil, fmt.Errorf("%w: package SID %q is not an app container package SID", ErrConfinement, text)
	}
	return sid, nil
}

//go:uintptrescapes
func derivePackageSID(profile string) (*syscall.SID, error) {
	name, err := syscall.UTF16PtrFromString(profile)
	if err != nil {
		return nil, err
	}
	var derived *syscall.SID
	result, _, _ := deriveSIDProc.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&derived)))
	// The function answers an HRESULT: any negative value is a refusal, and a
	// zero result with no SID is not an answer either.
	if int32(result) < 0 {
		return nil, fmt.Errorf("DeriveAppContainerSidFromAppContainerName %q: 0x%08x", profile, uint32(result))
	}
	if derived == nil {
		return nil, fmt.Errorf("DeriveAppContainerSidFromAppContainerName %q: no SID", profile)
	}
	// The derived SID is this process's allocation and Copy answers Go memory
	// that outlives it, so the owned block is released as soon as the copy is
	// taken.
	defer freeDerivedSID(derived)
	return derived.Copy()
}

func freeDerivedSID(sid *syscall.SID) {
	freeSIDProc.Call(uintptr(unsafe.Pointer(sid)))
}

// buildConfinedAttributes builds the five creation attributes this mode
// requires, in the order the official recipe names them. The list is adopted by
// the caller's attributeList the moment it is initialized, so an insertion that
// fails still leaves the deletion to the launch that owns it; the returned
// holds must outlive the list.
func buildConfinedAttributes(list *attributeList, job syscall.Handle, sid *syscall.SID, inherited []syscall.Handle, operations confinementOperations) (*confinedAttributes, error) {
	if len(inherited) == 0 {
		return nil, fmt.Errorf("%w: confined launch has no child pipe handles", ErrConfinement)
	}
	if sid == nil {
		return nil, fmt.Errorf("%w: confined launch has no package SID", ErrConfinement)
	}
	holds := &confinedAttributes{
		sid:         sid,
		handles:     inherited,
		security:    securityCapabilities{AppContainerSid: sid},
		jobs:        [1]syscall.Handle{job},
		packages:    processCreationAllApplicationPackagesOptOut,
		childPolicy: processCreationChildProcessRestricted,
	}
	list.discard = operations.discard
	list.holds = holds
	attributes, err := operations.initialize(confinedAttributeCount)
	if err != nil {
		return nil, fmt.Errorf("%w: creation attribute list: %w", ErrConfinement, err)
	}
	list.bytes = attributes
	updates := []struct {
		name      string
		attribute uintptr
		value     unsafe.Pointer
		size      uintptr
	}{
		{"inherited handle allowlist", attributeHandleList, unsafe.Pointer(&holds.handles[0]), uintptr(len(holds.handles)) * unsafe.Sizeof(holds.handles[0])},
		{"app container security capabilities", attributeSecurityCapabilities, unsafe.Pointer(&holds.security), unsafe.Sizeof(holds.security)},
		{"all application packages opt-out", attributeAllApplicationPackagesPolicy, unsafe.Pointer(&holds.packages), unsafe.Sizeof(holds.packages)},
		{"private job list", attributeJobList, unsafe.Pointer(&holds.jobs[0]), unsafe.Sizeof(holds.jobs[0])},
		{"restricted child process policy", attributeChildProcessPolicy, unsafe.Pointer(&holds.childPolicy), unsafe.Sizeof(holds.childPolicy)},
	}
	for _, update := range updates {
		if err := operations.update(list.bytes, update.attribute, update.value, update.size); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrConfinement, update.name, err)
		}
	}
	return holds, nil
}

//go:uintptrescapes
func createConfinedProcess(job syscall.Handle, request confinementCreation) (syscall.ProcessInformation, error) {
	_ = job
	var process syscall.ProcessInformation
	err := syscall.CreateProcess(request.application, &request.line[0], nil, nil, true, request.flags, request.environment, request.directory, &request.startup.StartupInfo, &process)
	return process, err
}

// tokenReadback is the outcome of the pre-resume token checks: the evidence the
// child earned, and any token handle this host opened and could not release.
// A handle returned in unreleased is still this launch's own and must be handed
// to the cleanup that owns the launch, not logged and forgotten.
type tokenReadback struct {
	evidence   childTokenEvidence
	unreleased syscall.Token
}

// verifyChildToken opens the actual child's primary token with TOKEN_QUERY,
// requires the classifications, the package SID and the empty capability list
// this mode requested, and releases that token exactly once. A readback refusal
// keeps its own cause and the release cause together; a release that fails
// refuses the launch, and its unclosed handle travels back to the caller's
// cleanup custody instead of being abandoned. The class enum alone documents
// nothing about the token's child-process flags, so that field is never decoded
// here.
func verifyChildToken(process syscall.Handle, confinement *confinementRequest, operations confinementOperations) (tokenReadback, error) {
	var token syscall.Token
	if err := syscall.OpenProcessToken(process, tokenQuery, &token); err != nil {
		return tokenReadback{}, fmt.Errorf("%w: open the actual child token: %w", ErrConfinement, err)
	}
	evidence, readErr := readChildToken(token, confinement, operations)
	// This host opened the token, so this host closes it: once, after the
	// readback is finished, with the result accounted for on both paths.
	closeErr := operations.closeToken(token)
	if closeErr == nil {
		if readErr != nil {
			return tokenReadback{}, readErr
		}
		return tokenReadback{evidence: evidence}, nil
	}
	// The handle was not released: it stays owned, and its cause survives
	// beside every readback cause.
	readback := tokenReadback{evidence: evidence, unreleased: token}
	if readErr != nil {
		return readback, errors.Join(readErr, fmt.Errorf("%w: release the child token: %w", ErrConfinement, closeErr))
	}
	return readback, fmt.Errorf("%w: release the child token: %w", ErrConfinement, closeErr)
}

func readChildToken(token syscall.Token, confinement *confinementRequest, operations confinementOperations) (childTokenEvidence, error) {
	appContainer, err := tokenFlag(token, tokenIsAppContainer, "TokenIsAppContainer", operations)
	if err != nil {
		return childTokenEvidence{}, err
	}
	lessPrivileged, err := tokenFlag(token, tokenIsLessPrivilegedAppContainer, "TokenIsLessPrivilegedAppContainer", operations)
	if err != nil {
		return childTokenEvidence{}, err
	}
	observedSID, err := tokenPackageSID(token, operations)
	if err != nil {
		return childTokenEvidence{}, err
	}
	capabilities, err := tokenCapabilityCount(token, operations)
	if err != nil {
		return childTokenEvidence{}, err
	}
	expected, err := confinement.sid.String()
	if err != nil {
		return childTokenEvidence{}, fmt.Errorf("%w: expected package SID: %w", ErrConfinement, err)
	}
	if observedSID != expected {
		return childTokenEvidence{}, fmt.Errorf("%w: child token package SID %q does not equal %q", ErrConfinement, observedSID, expected)
	}
	switch {
	case !appContainer:
		return childTokenEvidence{}, fmt.Errorf("%w: child token is not an app container token", ErrConfinement)
	case !lessPrivileged:
		return childTokenEvidence{}, fmt.Errorf("%w: child token is not a less privileged app container token", ErrConfinement)
	case capabilities != 0:
		return childTokenEvidence{}, fmt.Errorf("%w: child token carries %d capabilities", ErrConfinement, capabilities)
	}
	return childTokenEvidence{appContainer: appContainer, lessPrivileged: lessPrivileged, packageSID: observedSID, capabilities: capabilities}, nil
}

func tokenFlag(token syscall.Token, class uint32, name string, operations confinementOperations) (bool, error) {
	buffer, err := operations.token(syscall.Handle(token), class)
	if err != nil {
		return false, fmt.Errorf("%w: %s: %w", ErrConfinement, name, err)
	}
	if len(buffer) < 4 {
		return false, fmt.Errorf("%w: %s answered %d bytes", ErrConfinement, name, len(buffer))
	}
	return binary.LittleEndian.Uint32(buffer) != 0, nil
}

// tokenPackageSID reads the package SID a token answer carries. The documented
// answer holds a pointer to a SID inside that same answer, so the pointer is
// treated as an address to be proven in-buffer before a single byte of it is
// interpreted, and the conversion runs only on the copy this host owns.
func tokenPackageSID(token syscall.Token, operations confinementOperations) (string, error) {
	buffer, err := operations.token(syscall.Handle(token), tokenAppContainerSid)
	if err != nil {
		return "", fmt.Errorf("%w: TokenAppContainerSid: %w", ErrConfinement, err)
	}
	sid, err := ownedSID(buffer)
	// The answer stays owned until its pointer and SID have been consumed.
	runtime.KeepAlive(buffer)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrConfinement, err)
	}
	text, err := sid.String()
	if err != nil {
		return "", fmt.Errorf("%w: read the child token package SID: %w", ErrConfinement, err)
	}
	return text, nil
}

func tokenCapabilityCount(token syscall.Token, operations confinementOperations) (uint32, error) {
	buffer, err := operations.token(syscall.Handle(token), tokenCapabilities)
	if err != nil {
		return 0, fmt.Errorf("%w: TokenCapabilities: %w", ErrConfinement, err)
	}
	if len(buffer) < 4 {
		return 0, fmt.Errorf("%w: TokenCapabilities answered %d bytes", ErrConfinement, len(buffer))
	}
	count := binary.LittleEndian.Uint32(buffer)
	if uint64(len(buffer)) < 4+uint64(count)*uint64(tokenSIDAndAttributesBytes) {
		return 0, fmt.Errorf("%w: TokenCapabilities count %d exceeds its %d-byte buffer", ErrConfinement, count, len(buffer))
	}
	return count, nil
}

// ownedSID validates that the SID pointer an answer carries addresses a
// complete SID inside that very answer, and answers a copy this host owns.
//
// The pointer is a number in the answer, so the containment proof is arithmetic
// over that number and the answer's own length — never its capacity — and every
// header byte is read through Go's bounds-checked indexing. A pointer that is
// nil, below the buffer, at or past its end, or whose header or declared
// subauthority extent does not fit in the bytes that remain is refused before
// any native SID helper or conversion sees it. Only the owned copy is ever
// handed to a native call.
func ownedSID(buffer []byte) (*syscall.SID, error) {
	if len(buffer) < int(unsafe.Sizeof(uintptr(0))) {
		return nil, fmt.Errorf("TokenAppContainerSid answered %d bytes", len(buffer))
	}
	address := *(*uintptr)(unsafe.Pointer(&buffer[0]))
	if address == 0 {
		return nil, errors.New("token carries no app container SID")
	}
	base := uintptr(unsafe.Pointer(&buffer[0]))
	if address < base {
		return nil, errors.New("app container SID address precedes its answer buffer")
	}
	offset := address - base
	if offset > uintptr(len(buffer)) {
		return nil, errors.New("app container SID address lies past its answer buffer")
	}
	remaining := uintptr(len(buffer)) - offset
	if remaining < sidHeaderBytes {
		return nil, fmt.Errorf("app container SID header does not fit in the %d bytes left", remaining)
	}
	start := int(offset)
	revision, count := buffer[start], buffer[start+1]
	if revision != sidRevision {
		return nil, fmt.Errorf("app container SID revision %d is not the known revision", revision)
	}
	if count == 0 || count > maxSIDSubAuthorities {
		return nil, fmt.Errorf("app container SID declares %d subauthorities", count)
	}
	length := sidHeaderBytes + int(count)*4
	if length > maxSIDBytes {
		return nil, fmt.Errorf("app container SID length %d exceeds the maximum", length)
	}
	if remaining < uintptr(length) {
		return nil, fmt.Errorf("app container SID needs %d bytes over the %d left", length, remaining)
	}
	owned := make([]byte, length)
	copy(owned, buffer[start:start+length])
	sid := (*syscall.SID)(unsafe.Pointer(&owned[0]))
	if observed := syscall.GetLengthSid(sid); int(observed) != length {
		return nil, fmt.Errorf("app container SID length %d does not match its header %d", observed, length)
	}
	return sid, nil
}

// nativeTokenInformation runs the documented two-call query: the first call
// asks Windows for the required length, the second fills a buffer of exactly
// that length. A class the system will not answer, or an answer larger than
// this adapter will allocate, is refused before any buffer is trusted.
func nativeTokenInformation(token syscall.Handle, class uint32) ([]byte, error) {
	var needed uint32
	err := syscall.GetTokenInformation(syscall.Token(token), class, nil, 0, &needed)
	if err != nil && !errors.Is(err, syscall.ERROR_INSUFFICIENT_BUFFER) {
		return nil, fmt.Errorf("token information class %d size query: %w", class, err)
	}
	if needed == 0 || needed > maxTokenInformationBytes {
		return nil, fmt.Errorf("token information class %d answered %d bytes", class, needed)
	}
	buffer := make([]byte, needed)
	if err := syscall.GetTokenInformation(syscall.Token(token), class, &buffer[0], needed, &needed); err != nil {
		return nil, fmt.Errorf("token information class %d query: %w", class, err)
	}
	if int(needed) > len(buffer) {
		return nil, fmt.Errorf("token information class %d answered %d bytes into a %d-byte buffer", class, needed, len(buffer))
	}
	return buffer[:needed], nil
}

// verifyChildProcessPolicy requires the actual child to carry the restricted
// child-process policy: no child creation, and no secure-process escape. A
// failed or unsupported query refuses; the function's older documentation does
// not enumerate every newer policy, so the query itself is the evidence.
func verifyChildProcessPolicy(process syscall.Handle, operations confinementOperations) (processPolicyEvidence, error) {
	flags, err := operations.policy(process, processChildProcessPolicy)
	if err != nil {
		return processPolicyEvidence{}, fmt.Errorf("%w: child-process policy query: %w", ErrConfinement, err)
	}
	evidence := processPolicyEvidence{restricted: flags&processChildNoChildCreation != 0, allowsSecure: flags&processChildAllowSecure != 0}
	switch {
	case !evidence.restricted:
		return processPolicyEvidence{}, fmt.Errorf("%w: child-process policy does not restrict child creation (0x%08x)", ErrConfinement, flags)
	case evidence.allowsSecure:
		return processPolicyEvidence{}, fmt.Errorf("%w: child-process policy allows secure process creation (0x%08x)", ErrConfinement, flags)
	}
	return evidence, nil
}

func nativeProcessPolicy(process syscall.Handle, policy int32) (uint32, error) {
	var flags uint32
	if err := callBoolean(mitigationProc, uintptr(process), uintptr(policy), uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags)); err != nil {
		return 0, err
	}
	return flags, nil
}
