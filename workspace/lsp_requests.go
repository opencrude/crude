package workspace

import (
	"context"

	"crude/types/insight"
	"crude/workspace/document"
	"crude/workspace/livedoc"
)

// The workspace entry points for language features. livedoc owns the
// documents, their views and the requests; these calls supply the workspace's
// Local History where an edit needs a safety snapshot.

// RequestLSPCodeActions is an explicit, current-document, edit-only discovery.
// A null/empty response is scoped evidence at this source and selection, never a
// conclusion about project cleanliness or code-action semantic completeness.
func (w *Workspace) RequestLSPCodeActions(ctx context.Context, owner document.Owner, expected insight.Source, start, end int) (livedoc.CodeActionSet, error) {
	return w.LiveDocuments.RequestLSPCodeActions(ctx, owner, expected, start, end, w.LocalHistory)
}

// PrepareLSPCodeAction resolves at most this exact retained row and returns the
// same reviewed-edit capability used by rename. It never mutates files, executes
// a command or accepts caller-authored raw provider objects.
func (w *Workspace) PrepareLSPCodeAction(ctx context.Context, owner document.Owner, id, digest string, index int) (livedoc.ReviewedEditPreview, error) {
	return w.LiveDocuments.PrepareLSPCodeAction(ctx, owner, id, digest, index, w.LocalHistory)
}

// RequestLSPCompletions returns completions for one editor view and position.
func (w *Workspace) RequestLSPCompletions(ctx context.Context, owner document.Owner, source insight.Source, viewID string, sequence uint64, line, col int, trigger insight.LSPCompletionContext) (insight.LSPCompletionSet, error) {
	return w.LiveDocuments.RequestLSPCompletions(ctx, owner, source, viewID, sequence, line, col, trigger)
}

// InspectLSPCompletion borrows only the exact retained original row. Resolve
// cannot replace its insertion. Before acceptance (resolve=false), all original
// edits are validated atomically against the still-current canonical source.
func (w *Workspace) InspectLSPCompletion(ctx context.Context, owner document.Owner, id, digest, itemID string, resolve bool) (insight.LSPCompletionInspection, error) {
	return w.LiveDocuments.InspectLSPCompletion(ctx, owner, id, digest, itemID, resolve)
}

// RequestSelectionFormatting formats an editor selection through the language server.
func (w *Workspace) RequestSelectionFormatting(ctx context.Context, owner document.Owner, in insight.LSPFormattingRequest) (insight.LSPFormattingResult, error) {
	return w.LiveDocuments.RequestSelectionFormatting(ctx, owner, in)
}

// RequestLSPHighlights is a passive read over acknowledged canonical source. The
// answer never becomes a selection, an edit or a save; it is presentation only.
func (w *Workspace) RequestLSPHighlights(ctx context.Context, owner document.Owner, source insight.Source, line, col int) (insight.LSPHighlights, error) {
	return w.LiveDocuments.RequestLSPHighlights(ctx, owner, source, line, col)
}

// RequestLSPInlayHints is a read-only visible-range query over acknowledged
// canonical text, including unsaved text. A private view sequence invalidates
// its older work before dispatch, not just when the result eventually arrives.
func (w *Workspace) RequestLSPInlayHints(ctx context.Context, owner document.Owner, source insight.Source, viewID string, sequence uint64, span insight.LSPInlayRange) (insight.LSPInlaySet, error) {
	return w.LiveDocuments.RequestLSPInlayHints(ctx, owner, source, viewID, sequence, span)
}

// InspectLSPInlayHint selects only a retained original object. Resolve is an
// explicit tooltip-only observation; no caller-authored hint, command, text edit
// or label location can become an action through this route.
func (w *Workspace) InspectLSPInlayHint(ctx context.Context, owner document.Owner, id, digest string, index int, resolve bool) (insight.LSPInlayInspection, error) {
	return w.LiveDocuments.InspectLSPInlayHint(ctx, owner, id, digest, index, resolve)
}

// RequestLSPNavigation returns the navigation answer for one position in a document.
func (w *Workspace) RequestLSPNavigation(ctx context.Context, owner document.Owner, source insight.Source, kind string, line, col int, includeDeclaration bool) (insight.LSPNavigation, error) {
	return w.LiveDocuments.RequestLSPNavigation(ctx, owner, source, kind, line, col, includeDeclaration)
}

// InspectLSPNavigationTarget is an explicit selected-file read, not a second
// mutation or file-open owner. Operands confer no execution/write permission;
// canonical source ownership and the original live producer are still required.
// The shell must verify the observation against the actual opened buffer before
// positioning, because standard locations contain no target revision.
func (w *Workspace) InspectLSPNavigationTarget(ctx context.Context, owner document.Owner, boundary insight.Boundary, wire int, kind string, target insight.LSPNavigationTarget) (insight.LSPNavigationLanding, error) {
	return w.LiveDocuments.InspectLSPNavigationTarget(ctx, owner, boundary, wire, kind, target)
}

// PrepareLSPRename is the one native/connected rename preparation route. The
// actor supplies owner; expected identifies the invoking acknowledged source.
// Provider JSON is normalized here, never decoded and rebuilt by the shell.
func (w *Workspace) PrepareLSPRename(ctx context.Context, owner document.Owner, expected insight.Source, line, col int, name string) (livedoc.ReviewedEditPreview, error) {
	return w.LiveDocuments.PrepareLSPRename(ctx, owner, expected, line, col, name, w.LocalHistory)
}

// RequestLSPSemantic qualifies every answer against an acknowledged source and
// active owner. The core retains only bounded delta bases per view, and cancels
// older sequences before dispatch. A result ID never comes from a shell.
func (w *Workspace) RequestLSPSemantic(ctx context.Context, owner document.Owner, source insight.Source, view string, sequence uint64, span insight.LSPSemanticRange) (insight.LSPSemanticSet, error) {
	return w.LiveDocuments.RequestLSPSemantic(ctx, owner, source, view, sequence, span)
}
