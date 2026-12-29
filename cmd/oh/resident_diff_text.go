package main

import "github.com/origin-realm/origin/worldpack/oh/resident"

const (
	residentDiffMaxChanges = resident.ResidentDiffMaxChanges
	residentDiffMaxExcerpt = resident.ResidentDiffMaxExcerpt
)

type residentDiffChange = resident.ResidentDiffChange
type residentDiffSpan = resident.ResidentDiffSpan

func (d *residentDiff) compare(old, current string, show bool) {
	revision := resident.CompareResidentText(old, current, show)
	d.Summary, d.Changes, d.Truncated = revision.Summary, revision.Changes, revision.Truncated
}
