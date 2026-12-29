package entry

import (
	"slices"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
)

type existingReleaseStatus uint8

const (
	releaseMissing existingReleaseStatus = iota
	releaseMissingAfterSubmission
	releaseAllowed
	releaseInapplicable
)

func existingVolumeRelease(snapshot oh.Snapshot, family string) existingReleaseStatus {
	missing := releaseMissing
	for _, record := range snapshot.Log {
		if record.Rejection != "" {
			continue
		}
		// The first admitted release is authoritative even after a submission.
		if release := record.Entry.Release; release != nil {
			if release.MaxUSDCents == 0 && slices.ContainsFunc(release.Families, func(name string) bool {
				return strings.EqualFold(strings.TrimSpace(name), family)
			}) {
				return releaseAllowed
			}
			return releaseInapplicable
		}
		if record.Entry.Submission != nil {
			missing = releaseMissingAfterSubmission
		}
	}
	return missing
}

type releaseReceiptStatus uint8

const (
	releaseReceiptUnverified releaseReceiptStatus = iota
	releaseReceiptNoRelease
	releaseReceiptVerified
)

func volumeReleaseReceipt(after, base oh.Snapshot, want oh.Release) (oh.Record, releaseReceiptStatus) {
	appended := moveInAppended(after, base)
	if len(appended) == 0 {
		return oh.Record{}, releaseReceiptUnverified
	}

	// Only the first appended record can sign for this append. Unlike an
	// existing release, a new receipt must match the exact families and order.
	record := appended[0]
	actual := record.Entry.Release
	if record.Rejection != "" || actual == nil {
		return oh.Record{}, releaseReceiptNoRelease
	}
	if actual.Households != want.Households || actual.DecidedBy != want.DecidedBy ||
		actual.MaxUSDCents != 0 || !slices.Equal(actual.Families, want.Families) || displayRef(record.Ref) == "" {
		return oh.Record{}, releaseReceiptUnverified
	}
	return record, releaseReceiptVerified
}
