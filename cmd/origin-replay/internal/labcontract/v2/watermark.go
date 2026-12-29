package v2

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"
)

type RuleVersions struct {
	Ledger   string      `json:"ledger"`
	Backend  string      `json:"backend"`
	Replay   string      `json:"replay"`
	Protocol ArtifactRef `json:"protocol"`
}

// BatchPlan fixes the shard map before the batch starts writing.
type BatchPlan struct {
	ExperimentID string       `json:"experiment_id"`
	BatchID      string       `json:"batch_id"`
	Shards       []string     `json:"shards"`
	ShardMap     ArtifactRef  `json:"shard_map"`
	Inputs       ArtifactRef  `json:"inputs"`
	Rules        RuleVersions `json:"rules"`
}

type ShardCut struct {
	ShardID       string `json:"shard_id"`
	Count         uint64 `json:"count"`
	Head          Digest `json:"head,omitempty"`
	CarrierDigest Digest `json:"carrier_digest"`
}

type WatermarkBody struct {
	Version string     `json:"version"`
	Plan    BatchPlan  `json:"plan"`
	Shards  []ShardCut `json:"shards"`
}

type Watermark struct {
	ID Digest `json:"id"`
	WatermarkBody
}

func SealWatermark(plan BatchPlan, cuts []ShardCut) (Watermark, error) {
	plan.Shards = slices.Clone(plan.Shards)
	slices.Sort(plan.Shards)
	ordered := slices.Clone(cuts)
	slices.SortFunc(ordered, compareShards)
	body := WatermarkBody{Version: WatermarkVersion, Plan: plan, Shards: ordered}
	id, err := seal("origin.lab00/watermark/v2", body)
	if err != nil {
		return Watermark{}, err
	}
	mark := Watermark{ID: id, WatermarkBody: body}
	if err := mark.Validate(); err != nil {
		return Watermark{}, err
	}
	return mark, nil
}

// DecodeWatermark requires the independently retained expected watermark ID.
func DecodeWatermark(wire []byte, expected Digest) (Watermark, error) {
	mark, err := canonical[Watermark](wire)
	if err != nil {
		return Watermark{}, err
	}
	if !validDigest(expected) || mark.ID != expected {
		return Watermark{}, errors.New("watermark differs from the independently pinned ID")
	}
	if err := mark.Validate(); err != nil {
		return Watermark{}, err
	}
	return mark, nil
}

func (mark Watermark) CanonicalBytes() ([]byte, error) {
	if err := mark.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(mark)
}

func (mark Watermark) Validate() error {
	plan := mark.Plan
	if mark.Version != WatermarkVersion || !identifier.MatchString(plan.ExperimentID) || !identifier.MatchString(plan.BatchID) ||
		plan.Rules.Ledger != LedgerVersion || plan.Rules.Backend != BackendVersion || !identifier.MatchString(plan.Rules.Replay) {
		return errors.New("watermark needs the frozen batch, experiment and rule versions")
	}
	if err := errors.Join(plan.ShardMap.Validate(), plan.Inputs.Validate(), plan.Rules.Protocol.Validate()); err != nil {
		return err
	}
	if len(plan.Shards) == 0 || len(plan.Shards) != len(mark.Shards) {
		return errors.New("watermark must pin every planned shard exactly once")
	}
	for i, name := range plan.Shards {
		cut := mark.Shards[i]
		if !identifier.MatchString(name) || cut.ShardID != name || (i != 0 && plan.Shards[i-1] >= name) {
			return errors.New("watermark shard sets must be identical, sorted and unique")
		}
		if !validDigest(cut.CarrierDigest) || (cut.Count == 0 && (cut.Head != "" || cut.CarrierDigest != DigestBytes(nil))) ||
			(cut.Count != 0 && !validDigest(cut.Head)) {
			return errors.New("watermark shard has an invalid count, head or carrier digest")
		}
	}
	id, err := seal("origin.lab00/watermark/v2", mark.WatermarkBody)
	if err != nil {
		return err
	}
	if id != mark.ID {
		return errors.New("watermark does not bind its body")
	}
	return nil
}

// VerifyCuts compares actual verified carrier prefixes against every pinned cut.
func (mark Watermark) VerifyCuts(actual []ShardCut) error {
	if err := mark.Validate(); err != nil {
		return err
	}
	ordered := slices.Clone(actual)
	slices.SortFunc(ordered, compareShards)
	if !slices.Equal(mark.Shards, ordered) {
		return errors.New("actual shard heads, counts or carrier digests differ from the watermark")
	}
	return nil
}

func compareShards(a, b ShardCut) int { return cmp.Compare(a.ShardID, b.ShardID) }
