package chatprojection

// FileReference is the payload of a ui.FileLinkActionID link in a chat row
// that a managed checkout produced. It retains the producing turn’s managed checkout, not the currently selected checkout.
type FileReference struct{ Target, ExecutionID string }
