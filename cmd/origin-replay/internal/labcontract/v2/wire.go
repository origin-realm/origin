// Package v2 defines versioned ledger and backend contracts for the 0x00 lab.
package v2

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	v1 "github.com/origin-realm/origin/cmd/origin-replay/internal/labcontract"
)

const (
	LedgerVersion    = "origin.lab00/ledger/v2"
	BackendVersion   = "origin.lab00/backend/v2"
	WatermarkVersion = "origin.lab00/watermark/v2"
)

type Digest = v1.Digest
type ArtifactRef = v1.ArtifactRef
type Role = v1.Role
type Model = v1.Model
type BackendKind = v1.BackendKind
type Mode = v1.Mode
type CostClass = v1.CostClass
type Usage = v1.Usage
type PaidApproval = v1.PaidApproval
type BlockReason = v1.BlockReason

const (
	RoleAuthor    = v1.RoleAuthor
	RoleWorker    = v1.RoleWorker
	RoleReviewer  = v1.RoleReviewer
	RoleRederiver = v1.RoleRederiver
	RoleJudge     = v1.RoleJudge
	RoleMachine   = v1.RoleMachine
	RoleOwner     = v1.RoleOwner

	BackendCodexExec   = v1.BackendCodexExec
	BackendFreePool    = v1.BackendFreePool
	BackendOfficialAPI = v1.BackendOfficialAPI
	ModeDryRun         = v1.ModeDryRun
	ModeExecute        = v1.ModeExecute
	CostFree           = v1.CostFree
	CostSubscription   = v1.CostSubscription
	CostPaid           = v1.CostPaid

	BlockPolicy      = v1.BlockPolicy
	BlockPermission  = v1.BlockPermission
	BlockTransport   = v1.BlockTransport
	BlockIdentity    = v1.BlockIdentity
	BlockDecode      = v1.BlockDecode
	BlockTruncated   = v1.BlockTruncated
	BlockInputDrift  = v1.BlockInputDrift
	BlockInterrupted = v1.BlockInterrupted
)

func DigestBytes(data []byte) Digest { return v1.DigestBytes(data) }

var (
	identifier   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	digestForm   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	identityForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,159}$`)
)

func validDigest(d Digest) bool { return digestForm.MatchString(string(d)) }

func validUTC(value string) bool {
	at, err := time.Parse(time.RFC3339Nano, value)
	return err == nil && at.UTC().Format(time.RFC3339Nano) == value
}

func modelRole(role Role) bool {
	switch role {
	case RoleAuthor, RoleWorker, RoleReviewer, RoleRederiver, RoleJudge:
		return true
	default:
		return false
	}
}

func validModel(model Model) bool {
	return identifier.MatchString(model.Provider) && identityForm.MatchString(model.ID)
}

func canonical[T any](data []byte) (T, error) {
	var value T
	if len(data) == 0 || data[0] != '{' {
		return value, errors.New("expected a canonical JSON object")
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return value, err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return value, err
	}
	if !bytes.Equal(encoded, data) {
		return value, errors.New("JSON is not in its canonical representation")
	}
	return value, nil
}

func seal(domain string, value any) (Digest, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return DigestBytes(append([]byte(domain+"\x00"), data...)), nil
}
