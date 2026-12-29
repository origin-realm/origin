package main

import (
	"context"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

type returnedDraftArchive struct {
	Step    int    `json:"step"`
	Ref     oh.Ref `json:"ref,omitempty"`
	Meaning string `json:"meaning,omitempty"`
	Warning string `json:"warning,omitempty"`
}

func (cmd command) returnedDraftArchives(ctx context.Context, s oh.Snapshot) ([]returnedDraftArchive, error) {
	var refs []returnedDraftArchive
	var archive resident.Archive
	var openErr error
	for _, record := range s.Log {
		waste := record.Entry.Waste
		if record.Rejection != "" || waste == nil || !resident.IsReturnedDraftReason(waste.Reason) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(refs) == 0 {
			archive, openErr = resident.Open(cmd.dir)
		}
		row := returnedDraftArchive{Step: record.Step}
		err := openErr
		if err == nil {
			row.Ref, err = archive.ReturnedDraftRefAt(ctx, s, record.Step)
		}
		if err != nil || row.Ref == "" {
			row.Ref = ""
			row.Warning = "Could not verify the failed-draft marker or its attachment. Complete preservation of the attachment has not been established."
		} else {
			row.Meaning = "The archived attachment's binding can be verified; it is not a reviewed basis."
		}
		refs = append(refs, row)
	}
	return refs, ctx.Err()
}
