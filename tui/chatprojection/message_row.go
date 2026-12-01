package chatprojection

import "crude/types/attachment"

const ChatAttachmentOpenActionID = "chat.attachment-open"

type ChatAttachmentOpenPayload struct {
	MessageID string
	Target    attachment.Target
}

// ChatToggleActionID is the typed action shellchat emits when the user clicks
// a message's disclosure row (no drag). The viewmodel routes it to the active
// renderer's ToggleDisclosure.
const ChatToggleActionID = "chat.toggle-details"

const ChatRecoveryRetryActionID = "chat.retry-recovery"
const ChatWebSearchMethodsActionID = "chat.web-search-methods"

// ChatAgentOpenActionID opens the sub-agent a "Started agent" row names, as a
// tab or as a window (payload ChatAgentOpenPayload).
const ChatAgentOpenActionID = "chat.agent-open"

type ChatAgentOpenPayload struct {
	AgentID string
	Window  bool
}

type ChatRecoveryRetryPayload struct {
	AgentID, IncidentID string
	Generation          uint64
}

// ChatTogglePayload carries the message whose disclosure row was clicked.
type ChatTogglePayload struct {
	AgentID   string
	MessageID string
}

// MessageRow is one message's rendered chat lines for shellchat ui.VirtualList items.
// Height = len(Lines); RowPainter paints Lines[localRow] after compose/selection.
// Native is parallel to Lines; shellchat paints those structured cells.
type MessageRow struct {
	ExecutionID string
	ID          string
	// Version identifies the render that produced Lines and Native. It
	// changes whenever either is replaced and never repeats within one
	// Renderer, so a consumer that derives data from the lines (text find)
	// can tell a stale derivation from a current one without comparing text.
	// Zero means the lines are blank placeholders at an estimated height.
	Version              uint64
	Lines                []string
	Native               []PaintLine
	SubPaneID            string
	EmbeddedPanes        []string // panes opened inside this activity group
	ContextBoundary      bool
	ContextBoundaryStart int
	// Toggle distinguishes real disclosure rows from ToggleLine's zero value.
	// Manually-built and legacy rows therefore remain non-interactive.
	Toggle bool
	// ToggleAny collapses an expanded block from a click anywhere in that
	// block. Dragging still selects text and never toggles.
	ToggleAny bool
	// LeafToggles maps clickable tree-leaf rows to their own message IDs.
	// Shellchat checks these before the enclosing group's disclosure.
	LeafToggles map[int]string
	// ToggleLine is the 0-based local line within Lines (including any leading
	// spacer) that owns the disclosure affordance: clicking it with no
	// drag toggles expand/collapse. -1 means the message has no disclosure.
	ToggleLine int
}
