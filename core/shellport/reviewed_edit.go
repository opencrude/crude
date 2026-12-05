package shellport

import (
	"context"

	"crude/types/insight"
	"crude/workspace/livedoc"
)

// ReviewedEdits is an exact connected-document capability. The server binds the
// negotiated owner; the shell supplies only its acknowledged source at preview
// and an opaque ID/digest thereafter. All calls run off Update.
type ReviewedEdits interface {
	PrepareLSPRename(context.Context, insight.Source, int, int, string) (livedoc.ReviewedEditPreview, error)
	ApplyReviewedEdit(context.Context, string, string) (livedoc.ReviewedEditResult, error)
	ReleaseReviewedEdit(context.Context, string, string) error
	InspectReviewedEdit(context.Context, string, string) (livedoc.ReviewedEditResult, error)
}
