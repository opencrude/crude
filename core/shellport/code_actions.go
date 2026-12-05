package shellport

import (
	"context"

	"crude/types/insight"
	"crude/workspace/livedoc"
)

// CodeActions selects only retained canonical evidence. Applying its reviewed
// result uses ReviewedEdits; this interface adds no second mutation path.
type CodeActions interface {
	RequestLSPCodeActions(context.Context, insight.Source, int, int) (livedoc.CodeActionSet, error)
	PrepareLSPCodeAction(context.Context, string, string, int) (livedoc.ReviewedEditPreview, error)
	ReleaseLSPCodeActions(context.Context, string, string) error
}
