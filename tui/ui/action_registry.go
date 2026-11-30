package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// ActionID is a namespaced identifier for a user-invokable action.
// Convention: "domain.verb" (e.g. "palette.open", "file.save").
type ActionID string

// KeyBinding describes one key sequence that triggers an action.
type KeyBinding struct {
	// Key is a Bubble Tea key string or semantic chord token.
	Key string
	// Mod is the modifier mask (alternative matching for terminals
	// that encode modifiers differently, e.g. tmux ESC-prefix).
	Mod tea.KeyMod
	// Code is the key code for mod-based matching (0 = use Key only).
	Code int32
}

// MatchesKey reports whether a KeyPressMsg matches this binding.
func (b KeyBinding) MatchesKey(msg tea.KeyPressMsg) bool {
	if MatchesShortcut(msg, b.Key) {
		return true
	}
	if b.Mod != 0 && msg.Mod.Contains(b.Mod) && b.Code != 0 && msg.Code == b.Code {
		return true
	}
	return false
}

// FocusContext is the focus target where a binding is active.
// Empty = global (works everywhere). Non-empty = only when that
// focus target is active.
type FocusContext string

// ActionDef describes a user-invokable command with its metadata.
// The command palette, launcher shortcuts, status-bar hints, help
// surfaces, and keyboard dispatch all read from the same Action
// registry so displayed shortcuts can never drift from active
// bindings.
//
// This is distinct from the runtime `Action` struct (component.go)
// which is the event emitted by a control when the user activates
// it. ActionDef is the metadata definition; Action is the event.
type ActionDef struct {
	ID           ActionID
	Label        string // display label (e.g. "Find in Files")
	Description  string // short description for palette/help
	Icon         string // optional icon glyph
	Category     string // grouping label (e.g. "File", "Tools")
	Bindings     []KeyBinding
	FocusContext FocusContext // empty = global
	HintKey      string       // shortcut label for hints (e.g. "Ctrl+Alt+F")
	// DisplayOnly marks a registry entry that exists only to feed the
	// status-bar HintFor / HintLabelFor helpers; it has no runnable
	// command and MUST be hidden from the command palette. Status-bar
	// hint fragments (Close, Next, Navigate, …) are DisplayOnly.
	DisplayOnly bool
	// Contextual marks a runnable action that belongs to one surface (pane
	// arrangement, tab cycling, sidebar views, editor documentation). Its key
	// binding and that surface's menus invoke it; the palette omits it, as it
	// omits every FocusContext-bound action.
	Contextual bool
}

// ActionRegistry holds the set of registered actions. It is the
// single source of truth for keyboard shortcuts and their display
// labels.
//
// Phase 5 foundation: the registry is defined here. Product keyboard
// dispatch migrates to query the registry over time. Until then,
// the existing keyboard.go switches coexist with the registry;
// the registry is authoritative for display labels (palette,
// launcher, status hints) and the keyboard dispatch is being
// progressively migrated to call MatchGlobal.
type ActionRegistry struct {
	actions []*ActionDef
	byID    map[ActionID]*ActionDef
}

// NewActionRegistry creates an empty registry.
func NewActionRegistry() *ActionRegistry {
	return &ActionRegistry{byID: make(map[ActionID]*ActionDef)}
}

// Register adds an action to the registry. If an action with the
// same ID already exists, it is replaced.
func (r *ActionRegistry) Register(a *ActionDef) {
	if r.byID == nil {
		r.byID = make(map[ActionID]*ActionDef)
	}
	if existing, ok := r.byID[a.ID]; ok {
		// Replace in-place in the slice.
		for i, e := range r.actions {
			if e == existing {
				r.actions[i] = a
				break
			}
		}
	} else {
		r.actions = append(r.actions, a)
	}
	r.byID[a.ID] = a
}

// Get returns the action for id, or nil.
func (r *ActionRegistry) Get(id ActionID) *ActionDef {
	if r.byID == nil {
		return nil
	}
	return r.byID[id]
}

// All returns all registered actions.
func (r *ActionRegistry) All() []*ActionDef {
	out := make([]*ActionDef, len(r.actions))
	copy(out, r.actions)
	return out
}

// ByCategory groups actions by their Category field.
func (r *ActionRegistry) ByCategory() map[string][]*ActionDef {
	out := make(map[string][]*ActionDef)
	for _, a := range r.actions {
		out[a.Category] = append(out[a.Category], a)
	}
	return out
}

// MatchGlobal checks all global bindings (FocusContext == "") against
// the key press and returns the matching action, or nil.
func (r *ActionRegistry) MatchGlobal(msg tea.KeyPressMsg) *ActionDef {
	for _, a := range r.actions {
		if a.FocusContext != "" {
			continue
		}
		for _, b := range a.Bindings {
			if b.MatchesKey(msg) {
				return a
			}
		}
	}
	return nil
}

// MatchContext checks bindings for the given focus context and
// returns the matching action, or nil.
func (r *ActionRegistry) MatchContext(ctx FocusContext, msg tea.KeyPressMsg) *ActionDef {
	for _, a := range r.actions {
		if a.FocusContext != ctx {
			continue
		}
		for _, b := range a.Bindings {
			if b.MatchesKey(msg) {
				return a
			}
		}
	}
	return nil
}

// HintFor returns the display shortcut string for an action ID,
// or "" if the action has no bindings.
func (r *ActionRegistry) HintFor(id ActionID) string {
	a := r.Get(id)
	if a == nil || a.HintKey != "" {
		if a != nil {
			return a.HintKey
		}
		return ""
	}
	if len(a.Bindings) == 0 {
		return ""
	}
	return a.Bindings[0].Key
}

// HintLabelFor returns a combined shortcut+label string suitable for
// rendering in the status-bar contextual help section. The format is
// "<Shortcut> <label>" (e.g. "Ctrl+S save", "Enter send"). Returns ""
// if the action has no HintKey or Bindings.
func (r *ActionRegistry) HintLabelFor(id ActionID) string {
	a := r.Get(id)
	if a == nil {
		return ""
	}
	hint := r.HintFor(id)
	if hint == "" {
		return ""
	}
	return FormatShortcut(hint) + " " + strings.ToLower(a.Label)
}

// FormatShortcut returns a human-readable shortcut string from a
// key string, normalizing for display (e.g. "ctrl+alt+p" → "Ctrl+Alt+P").
// Semantic chord tokens (CommitChord, NewlineChord, …) resolve to the key the
// current terminal actually delivers. Capitalisation is rune-correct so
// multi-byte glyphs (↑↓, emoji) are never split into invalid UTF-8 / U+FFFD
// replacement characters.
func FormatShortcut(key string) string {
	if label, ok := ChordLabel(key); ok {
		return label
	}
	parts := strings.Split(key, "+")
	for i, p := range parts {
		runes := []rune(p)
		if len(runes) == 0 {
			continue
		}
		parts[i] = strings.ToUpper(string(runes[0])) + string(runes[1:])
	}
	return strings.Join(parts, "+")
}

// DefaultRegistry returns a registry pre-populated with the global
// actions used by Crude. This is the single source of truth for
// shortcuts: the command palette, launcher, status hints, and
// keyboard dispatch all read from here.
func DefaultRegistry() *ActionRegistry {
	r := NewActionRegistry()
	for _, a := range defaultActions {
		r.Register(a)
	}
	for _, a := range EditorActions() {
		def := a.ActionDef
		r.Register(&def)
	}
	return r
}

// defaultActions is the canonical list of global actions and their
// keybindings. Product code registers additional context-specific
// actions at runtime, but these globals are always available.
//
// The command palette lists only commands that make sense from anywhere,
// grouped Session, File, View, Git, App (see paletteEntriesFromRegistry).
// Hidden from the palette:
//   - palette.open (self-reference; opening it from itself is a no-op)
//   - DisplayOnly entries (status-bar hint fragments)
//   - Contextual and FocusContext-bound actions, which belong to their own
//     surface's keys and menus
//
// Session commands that act on the selected conversation (/plan, /goal,
// /fork, /undo, /yolo, …) are composer slash commands, not palette entries.
//
// Icons are single-rune glyphs that render at display width 1 under
// the shared grapheme-width path. Do NOT use emoji or ZWJ sequences
// here; the layout math in tui/ui/list.go would break.
var defaultActions = []*ActionDef{
	// ─── Self-reference: hidden from the palette (palette.open is the
	//     menu you launched the palette FROM; never shown as a result). ───
	{
		ID:          "palette.open",
		Label:       "Command Palette",
		Description: "search and run commands",
		Icon:        "⌘",
		Category:    "System",
		Bindings: []KeyBinding{
			{Key: "ctrl+alt+p"},
			{Key: "ctrl+alt+P"},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'p'},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'P'},
		},
		HintKey: "Ctrl+Alt+P",
	},

	// ─── Session ─────────────────────────────────────────────────────
	{
		ID:          "agent.newSession",
		Label:       "New Session",
		Description: "start a fresh session",
		Icon:        "✦",
		Category:    "Session",
	},
	{
		ID:          "app.sessions",
		Label:       "Sessions",
		Description: "browse and resume past sessions",
		Icon:        "⊟",
		Category:    "Session",
		// Ctrl+Alt+S: free of collisions with palette (Ctrl+Alt+P), find
		// (Ctrl+Alt+F), sidebar (Ctrl+B), composer (Alt+C), save (Ctrl+S
		// editor-only), and quit (Ctrl+Q). Available while tabs are open because
		// the launcher is unreachable then.
		Bindings: []KeyBinding{
			{Key: "ctrl+alt+s"},
			{Key: "ctrl+alt+S"},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 's'},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'S'},
		},
		HintKey: "Ctrl+Alt+S",
	},
	{
		ID:          "composer.toggle",
		Label:       "Compose Prompt",
		Description: "compose a detailed prompt",
		Icon:        "✏",
		Category:    "Session",
		Bindings:    []KeyBinding{{Key: "alt+c"}},
		HintKey:     "Alt+C",
	},
	{
		ID:          "file.attach",
		Label:       "Attach File",
		Description: "attach a file to the next prompt",
		Icon:        "⧉",
		Category:    "Session",
		Bindings:    []KeyBinding{{Key: "ctrl+o"}},
		HintKey:     "Ctrl+O",
	},
	{ID: "board.browse", Label: "Agent Board", Description: "inspect collaborations, participants and peer messages without waking agents", Icon: "▦", Category: "Session"},
	{
		ID:          "memory.browse",
		Label:       "Workspace Memory",
		Description: "browse, pin, and forget durable agent memories",
		Icon:        "◆",
		Category:    "Session",
		// Ctrl+Alt+M: free of collisions with palette (Ctrl+Alt+P),
		// sessions (Ctrl+Alt+S), and find (Ctrl+Alt+F).
		Bindings: []KeyBinding{
			{Key: "ctrl+alt+m"},
			{Key: "ctrl+alt+M"},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'm'},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'M'},
		},
		HintKey: "Ctrl+Alt+M",
	},
	{
		ID:          "app.copyLastAssistant",
		Label:       "Copy Last Reply",
		Description: "copy the last assistant reply to the clipboard",
		Icon:        "⎘",
		Category:    "Session",
	},

	// ─── File ────────────────────────────────────────────────────────
	{ID: "file.newBuffer", Label: "New Unnamed File", Description: "edit a new file and choose its name when saving", Icon: "□", Category: "File"},
	{ID: "file.encoding", Label: "File Encoding", Description: "inspect the current encoding or save text with another encoding", Icon: "≡", Category: "File"},
	{
		ID:           "file.save",
		Label:        "Save",
		Description:  "save current file",
		Icon:         "↓",
		Category:     "File",
		FocusContext: "editor",
		Bindings:     []KeyBinding{{Key: "ctrl+s"}},
		HintKey:      "Ctrl+S",
	},
	{
		ID:          "file.new",
		Label:       "New File",
		Description: "create a new file in the workspace",
		Icon:        "+",
		Category:    "File",
	},
	{
		ID:          "file.close",
		Label:       "Close Tab",
		Description: "close the active editor tab",
		Icon:        "✕",
		Category:    "File",
		Bindings:    []KeyBinding{{Key: "ctrl+w"}},
		HintKey:     "Ctrl+W",
	},
	{
		ID:          "file.revealInTree",
		Label:       "Reveal in Tree",
		Description: "expand the file tree to the active file",
		Icon:        "▸",
		Category:    "File",
	},
	{
		ID:          "search.project.open",
		Label:       "Find in Files",
		Description: "search file names and contents",
		Icon:        "⌕",
		Category:    "File",
		Bindings: []KeyBinding{
			{Key: "ctrl+alt+f"},
			{Key: "ctrl+alt+F"},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'f'},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'F'},
		},
		HintKey: "Ctrl+Alt+F",
	},
	{
		ID:          "search.file.open",
		Label:       "Go to File",
		Description: "find a file by its name or path",
		Icon:        "↗",
		Category:    "File",
		Bindings: []KeyBinding{
			{Key: "ctrl+alt+y"},
			{Key: "ctrl+alt+Y"},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'y'},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'Y'},
		},
		HintKey: "Ctrl+Alt+Y",
	},
	{
		ID:          "search.project.replace",
		Label:       "Replace in Files",
		Description: "find and replace across the project",
		Icon:        "⇅",
		Category:    "File",
		Bindings: []KeyBinding{
			{Key: "ctrl+alt+h"},
			{Key: "ctrl+alt+H"},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'h'},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'H'},
		},
		HintKey: "Ctrl+Alt+H",
	},
	{ID: "editor.privateRecovery", Label: "Recover Editor Drafts", Description: "preview and recover retained private drafts and discard backups", Icon: "↺", Category: "File"},

	// ─── Edit ────────────────────────────────────────────────────────
	{ID: "edit.actions", Label: "Editor actions", Category: "Edit", FocusContext: "editor", Bindings: []KeyBinding{{Key: "alt+/"}}, HintKey: "Alt+/"},
	{
		ID:           "edit.undo",
		Label:        "Undo Typing",
		Description:  "undo the last editor edit",
		Icon:         "↩",
		Category:     "Edit",
		FocusContext: "editor",
		Bindings:     []KeyBinding{{Key: "ctrl+z"}, {Key: "super+z"}},
		HintKey:      "Ctrl+Z",
	},
	{
		ID:           "edit.redo",
		Label:        "Redo Typing",
		Description:  "redo the last undone editor edit",
		Icon:         "↪",
		Category:     "Edit",
		FocusContext: "editor",
		Bindings:     []KeyBinding{{Key: "ctrl+y"}, {Key: "ctrl+shift+z"}, {Key: "ctrl+shift+Z"}, {Key: "super+shift+z"}, {Key: "super+shift+Z"}},
		HintKey:      "Ctrl+Y",
	},
	{
		ID:           "edit.find",
		Label:        "Find",
		Description:  "search within the current file",
		Icon:         "≡",
		Category:     "Edit",
		FocusContext: "editor",
		Bindings:     []KeyBinding{{Key: "ctrl+f"}},
		HintKey:      "Ctrl+F",
	},
	{
		ID:           "edit.replace",
		Label:        "Replace",
		Description:  "find and replace within the current file",
		Icon:         "⇄",
		Category:     "Edit",
		FocusContext: "editor",
		Bindings:     []KeyBinding{{Key: "ctrl+h"}},
		HintKey:      "Ctrl+H",
	},
	{
		ID:           "edit.gotoLine",
		Label:        "Go to Line",
		Description:  "jump to a line in the current file",
		Icon:         "↦",
		Category:     "Edit",
		FocusContext: "editor",
		Bindings:     []KeyBinding{{Key: "ctrl+g"}},
		HintKey:      "Ctrl+G",
	},
	{
		ID:           "edit.format",
		Label:        "Format Document",
		Description:  "format the current file with its language formatter",
		Icon:         "⇶",
		Category:     "Edit",
		FocusContext: "editor",
		// Terminals spell modified letters in canonical alt-then-shift order and
		// may carry the shifted character as text, so match the modifier/Code pair.
		Bindings: []KeyBinding{
			{Key: "alt+shift+f"},
			{Key: "shift+alt+f"},
			{Mod: tea.ModAlt | tea.ModShift, Code: 'f'},
		},
		HintKey: "Shift+Alt+F",
	},
	{
		ID:           "edit.formatProject",
		Label:        "Format Project",
		Description:  "format saved project files with each language's formatter",
		Icon:         "⇶",
		Category:     "Edit",
		FocusContext: "editor",
	},
	{
		ID:           "tree.refresh",
		Label:        "Refresh Tree",
		Description:  "reload the file tree from disk",
		Category:     "View",
		FocusContext: "tree",
		Bindings:     []KeyBinding{{Key: "ctrl+r"}},
		HintKey:      "Ctrl+R",
		DisplayOnly:  true,
	},
	{
		ID:           "tree.toggleHidden",
		Label:        "Toggle Hidden Files",
		Description:  "show or hide dotfiles in the file tree",
		Category:     "View",
		FocusContext: "tree",
		Bindings:     []KeyBinding{{Key: "ctrl+."}},
		HintKey:      "Ctrl+.",
		DisplayOnly:  true,
	},

	// ─── View ────────────────────────────────────────────────────────
	{
		ID:          "view.toggle.sidebar",
		Label:       "Toggle Sidebar",
		Description: "show or hide the file tree",
		Icon:        "☰",
		Category:    "View",
		Bindings:    []KeyBinding{{Key: "ctrl+b"}},
		HintKey:     "Ctrl+B",
	},
	{
		ID:          "view.focus.sidebar",
		Label:       "Focus File Tree",
		Description: "move keyboard focus to the file tree",
		Icon:        "▤",
		Category:    "View",
		Bindings: []KeyBinding{
			{Key: "ctrl+1"},
			{Mod: tea.ModCtrl, Code: '1'},
		},
		HintKey:    "Ctrl+1",
		Contextual: true,
	},
	{
		ID:          "view.activity.files",
		Label:       "Files",
		Description: "show the file explorer in the sidebar",
		Icon:        "F",
		Category:    "View",
		Bindings:    []KeyBinding{{Key: "ctrl+shift+e"}, {Mod: tea.ModCtrl | tea.ModShift, Code: 'e'}},
		HintKey:     "Ctrl+Shift+E",
		Contextual:  true,
	},
	{
		ID:          "view.activity.agents",
		Label:       "Agents",
		Description: "show open agents in the sidebar",
		Icon:        "A",
		Category:    "View",
		Bindings:    []KeyBinding{{Key: "ctrl+shift+a"}, {Mod: tea.ModCtrl | tea.ModShift, Code: 'a'}},
		HintKey:     "Ctrl+Shift+A",
		Contextual:  true,
	},
	{
		ID:          "terminal.picker",
		Label:       "Select Terminal",
		Description: "select a docked or floating terminal without changing the sidebar",
		Icon:        "T",
		Category:    "View",
		Bindings:    []KeyBinding{{Key: "ctrl+shift+u"}, {Mod: tea.ModCtrl | tea.ModShift, Code: 'u'}},
		HintKey:     "Ctrl+Shift+U",
	},
	{
		ID:          "view.activity.git",
		Label:       "Source Control",
		Description: "stage, commit and preview changes in the Git panel",
		Icon:        "G",
		Category:    "Git",
		Bindings: []KeyBinding{
			{Key: "ctrl+alt+g"},
			{Key: "ctrl+alt+G"},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'g'},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'G'},
		},
		HintKey: "Ctrl+Alt+G",
	},
	{ID: "git.review", Label: "Review All Changes", Description: "every changed file as one scrollable diff in the main area", Icon: "±", Category: "Git"},
	{ID: "git.history", Label: "Git History", Description: "browse recent commits and their changes in the Git panel", Category: "Git"},
	{ID: "git.lfs.install", Label: "Set Up Git LFS", Description: "configure large file filters and hooks for this repository", Category: "Git"},
	{ID: "git.lfs.pull", Label: "Download Git LFS Files", Description: "download large file content for the current checkout", Category: "Git"},
	{ID: "markdown.preview", Label: "Markdown Preview", Description: "show the Markdown file as a rendered document", Icon: "◧", Category: "View"},
	{ID: "markdown.split", Label: "Markdown Side by Side", Description: "show the Markdown source and its rendered document together", Icon: "◫", Category: "View"},
	{ID: "markdown.source", Label: "Markdown Source", Description: "show the Markdown file as editable source", Icon: "¶", Category: "View"},
	{ID: "markdown.cycle", Label: "Next Markdown View", Description: "switch between preview, side by side and source", Category: "View",
		FocusContext: "editor", Bindings: []KeyBinding{{Key: "alt+v"}, {Mod: tea.ModAlt, Code: 'v'}}, HintKey: "Alt+V"},
	{ID: "view.activity.skills", Label: "Skills", Description: "show workspace skills in the sidebar", Category: "View", Contextual: true},
	{ID: "view.activity.mcp", Label: "MCP", Description: "show workspace MCP connections in the sidebar", Category: "View", Contextual: true},
	{ID: "workspace.panel.hide", Label: "Hide Workspace Panel", Description: "hide the panel without stopping processes or deleting drafts", Category: "View", Bindings: []KeyBinding{{Key: "ctrl+alt+j"}, {Mod: tea.ModCtrl | tea.ModAlt, Code: 'j'}}, HintKey: "Ctrl+Alt+J", Contextual: true},
	{ID: "workspace.panel.tab", Label: "Open Panel as Tab", Description: "move the visible dock panel into the main tabs, like a file or agent", Category: "View", Contextual: true},
	{ID: "workspace.panel.window", Label: "Open Panel as Window", Description: "move the visible dock panel into its own movable window", Category: "View", Contextual: true},
	{ID: "tab.window", Label: "Open Tab in Window", Description: "move the focused tab into its own movable, resizable window", Category: "View", Contextual: true},
	{
		ID:          "terminal.new",
		Label:       "New Terminal",
		Description: "open a new tabbed terminal (Ghostty-pinned PTY)",
		Icon:        "$",
		Category:    "View",
		Bindings: []KeyBinding{
			{Key: "ctrl+shift+`"},
			{Mod: tea.ModCtrl | tea.ModShift, Code: '`'},
			{Key: "ctrl+shift+~"},
			{Mod: tea.ModCtrl | tea.ModShift, Code: '~'},
		},
		HintKey: "Ctrl+Shift+`",
	},
	{
		ID:          "terminal.toggle",
		Label:       "Toggle Terminal",
		Description: "focus the last terminal or open a new one",
		Icon:        ">_",
		Category:    "View",
		Bindings: []KeyBinding{
			{Key: "ctrl+`"},
			{Mod: tea.ModCtrl, Code: '`'},
			{Key: "ctrl+alt+t"},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 't'},
			{Key: "alt+f12"},
			{Mod: tea.ModAlt, Code: tea.KeyF12},
		},
		HintKey: "Alt+F12",
	},
	{
		ID:          "terminal.menu",
		Label:       "Terminal Actions",
		Description: "copy, paste, take input control or move the current terminal",
		Icon:        "⌨",
		Category:    "View",
	},
	{
		ID:          "status.overview",
		Label:       "Workspace Status",
		Description: "inspect tabs and workspace health",
		Icon:        "◉",
		Category:    "View",
	},

	// ─── Tabs ────────────────────────────────────────────────────────
	{
		ID:          "tabs.next",
		Label:       "Next Tab",
		Description: "switch to the next editor tab",
		Icon:        "→",
		Category:    "Tabs",
		Bindings:    []KeyBinding{{Key: "ctrl+]"}},
		HintKey:     "Ctrl+]",
		Contextual:  true,
	},
	{
		ID:          "tabs.previous",
		Label:       "Previous Tab",
		Description: "switch to the previous editor tab",
		Icon:        "←",
		Category:    "Tabs",
		Bindings:    []KeyBinding{{Key: "ctrl+["}},
		HintKey:     "Ctrl+[",
		Contextual:  true,
	},

	// ─── Agent ───────────────────────────────────────────────────────

	// ─── Tools (LSP, Composer, Settings, Safety) ─────────────────────
	{ID: "remote.connect", Label: "Connect to…", Description: "open saved remote connections and add a destination", Category: "App"},
	{ID: "remote.switch", Label: "Switch backend", Description: "choose Local or a saved remote backend", Category: "App"},
	{ID: "remote.health", Label: "Connection Details", Description: "inspect the current shell-to-core connection", Category: "App"},
	{
		ID:          "settings.open",
		Label:       "Application Settings",
		Description: "app-wide theme, editor, LSP, UI, font, and credentials",
		Icon:        "⚙",
		Category:    "App",
	},
	{
		ID:          "settings.workspace",
		Label:       "Workspace Settings",
		Description: "project overrides on top of application settings",
		Icon:        "⬡",
		Category:    "App",
	},
	{
		ID:          "lsp.outline",
		Label:       "Go to Symbol",
		Description: "document outline — jump to any function or class",
		Icon:        "§",
		Category:    "File",
		Bindings:    []KeyBinding{{Key: "alt+o"}},
		HintKey:     "Alt+O",
	},
	{ID: "lsp.hover", Label: "Symbol Documentation", Description: "show language-server documentation at the editor cursor", Icon: "i", Category: "Tools", HintKey: "Alt+K", Contextual: true},
	{ID: "lsp.definition", Label: "Go to Definition", Description: "navigate to a source-qualified definition at the editor cursor",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+."}}, HintKey: "Alt+."},
	{ID: "lsp.typeDefinition", Label: "Go to Type Definition", Description: "navigate to the declared type at the editor cursor",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+t"}}, HintKey: "Alt+T"},
	{ID: "lsp.implementation", Label: "Go to Implementation", Description: "choose an implementation at the editor cursor",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+m"}}, HintKey: "Alt+M"},
	{ID: "lsp.references", Label: "Find References", Description: "inspect source-qualified references including declarations",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+;"}}, HintKey: "Alt+;"},
	{ID: "lsp.signature", Label: "Parameter Information", Description: "inspect the callable signature and active parameter at the editor cursor",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+i"}, {Key: "ctrl+shift+space"}}, HintKey: "Alt+I"},
	{ID: "plan.evidence", Label: "Review Investigation Evidence", Description: "read the tests and results recorded for a plan revision", Category: "Session"},
	{ID: "plan.review", Label: "Review Plan", Description: "open the session's newest proposed plan to edit it and add comments", Icon: "✎", Category: "Session"},
	{ID: "plan.send", Label: "Send Plan Comments", Description: "send your comments and edits; the agent revises the plan", Icon: "✉", Category: "Session"},
	{ID: "plan.implement", Label: "Implement Plan", Description: "turn Plan mode off and implement the plan as you see it", Icon: "▶", Category: "Session"},
	{ID: "plan.addComment", Label: "Add Comment", Description: "comment on the selected plan text, or edit the comment at the caret",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "ctrl+alt+c"}, {Mod: tea.ModCtrl | tea.ModAlt, Code: 'c'}}, HintKey: "Ctrl+Alt+C"},
	{ID: "plan.nextComment", Label: "Next Comment", Description: "go to the next comment in the plan",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+f9"}}, HintKey: "Alt+F9"},
	{ID: "plan.previousComment", Label: "Previous Comment", Description: "go to the previous comment in the plan",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "shift+alt+f9"}, {Key: "alt+shift+f9"}}, HintKey: "Shift+Alt+F9"},
	{ID: "ai.ask", Label: "Ask Crude", Description: "ask about the code in the chat beside it",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: AskCrudeKey}}, HintKey: "Ctrl+K"},
	{ID: "ai.suggest", Label: "Ask Errand for a Suggestion", Description: "suggest the next edit at the caret",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+\\"}}, HintKey: "Alt+\\"},
	{ID: "lsp.codeActions", Label: "Code Actions", Description: "inspect edit-only language actions for the saved editor source and selection",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: CodeActionsChord}}, HintKey: CodeActionsChord},
	{ID: "lsp.restart", Label: "Restart Language Servers", Description: "restart enabled servers for open editor documents", Icon: "↻", Category: "App"},
	{ID: "lsp.inlayInspect", Label: "Inspect Inlay Hints", Description: "read source-qualified inline labels and inert original tooltip evidence",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+j"}}, HintKey: "Alt+J"},
	{ID: "lsp.inlayShow", Label: "Show Inlay Hints", Description: "show read-only inline hints in this editor if enabled in Code Intelligence settings",
		Category: "View"},
	{ID: "lsp.inlayHide", Label: "Hide Inlay Hints", Description: "hide and release read-only hints in this editor view only",
		Category: "View"},
	{ID: "lsp.inlayRefresh", Label: "Refresh Inlay Hints", Description: "request fresh read-only hint evidence for this visible editor range",
		Category: "View"},
	{ID: "lsp.problems", Label: "Problems", Description: "inspect reported workspace diagnostics", Icon: "!", Category: "View"},

	// ─── System (sessions, undo, theme, copy) ────────────────────────
	{
		ID:          "performance.open",
		Label:       "Performance",
		Description: "live UI, core, agent and service performance with a diagnosis",
		Icon:        "⚡",
		Category:    "View",
	},
	{
		ID:          "history.open",
		Label:       "Local History",
		Description: "browse workspace snapshots and restore previews",
		Icon:        "◷",
		Category:    "File",
	},
	{ID: "notifications.test", Label: "Test Desktop Notification", Description: "show a sample desktop notification now to check the system settings", Category: "View"},
	{ID: "update.check", Label: "Check for Updates", Description: "look for a newer Crude release now", Category: "App"},
	{ID: "update.restart", Label: "Restart to Update", Description: "restart Crude into the installed update when agents finish", Category: "App"},
	{ID: "diagnostics.report", Label: "Save Diagnostics Report", Description: "save one zip of logs, crash reports and state to send with a bug report", Category: "App"},
	{ID: "history.snapshot", Label: "Snapshot Workspace", Description: "capture the current workspace state now", Icon: "●", Category: "File"},
	{
		ID:          "app.toggleTheme",
		Label:       "Next Theme",
		Description: "cycle through theme presets",
		Icon:        "◐",
		Category:    "App",
	},
	{
		ID:          "app.quit",
		Label:       "Quit",
		Description: "close the active window or tab, then quit",
		Icon:        "✖",
		Category:    "App",
		Bindings:    []KeyBinding{{Key: "ctrl+q"}},
		HintKey:     "Ctrl+Q",
	},

	// ─── Chat input context actions (FocusContext: "chat") ───
	// DisplayOnly: "Send" and "New line" are contextual hints for the
	// status bar, not palette commands. They fire through the chat
	// input's own key dispatch (dispatchChatKey → input.Update), not
	// through executePaletteCommand. Marking them DisplayOnly keeps
	// them out of the palette (where they would be inert dead entries)
	// while HintLabelFor continues to surface them in the status bar.
	{
		ID:           "input.submit",
		Label:        "Send",
		Description:  "submit message to agent",
		Category:     "Chat",
		FocusContext: "chat",
		HintKey:      "Enter",
		DisplayOnly:  true,
	},
	{
		ID:           "input.newline",
		Label:        "New line",
		Description:  "insert line break in input",
		Category:     "Chat",
		FocusContext: "chat",
		HintKey:      NewlineChord,
		DisplayOnly:  true,
	},
	{
		ID:           "chat.find",
		Label:        "Find in chat",
		Description:  "search the conversation shown in this chat",
		Category:     "Chat",
		FocusContext: "chat",
		Bindings:     []KeyBinding{{Key: "ctrl+f"}},
		HintKey:      "Ctrl+F",
		Contextual:   true,
	},
	{
		ID:           "chat.toggle-details",
		Label:        "Expand/collapse details",
		Description:  "toggle the newest expandable chat block",
		Category:     "Chat",
		FocusContext: "chat",
		Bindings:     []KeyBinding{{Key: "ctrl+alt+e"}},
		HintKey:      "Ctrl+Alt+E",
		DisplayOnly:  true,
	},

	// ─── Contextual status-bar hints (display-first) ───
	// DisplayOnly entries under this header feed HintLabelFor in the status
	// bar. They are banished from the palette (paletteEntriesFromRegistry).
	// Find/replace hint fragments live here too: the in-buffer popup stays
	// chrome-clean (no hint row) and contextualHelpSegments routes focused
	// find-replace windows to these DisplayOnly descriptors.
	{
		ID:          "find.hint.filters",
		Label:       "Toggle filters",
		Description: "toggle case, word, or regex match filters",
		Category:    "Find",
		HintKey:     "Alt+C/W/R",
		DisplayOnly: true,
	},
	{
		ID:          "find.hint.navigate",
		Label:       "Next match",
		Description: "move to the next match",
		Category:    "Find",
		HintKey:     "Enter",
		DisplayOnly: true,
	},
	{
		ID:          "find.hint.previous",
		Label:       "Prev match",
		Description: "move to the previous match",
		Category:    "Find",
		HintKey:     PreviousMatchChord,
		DisplayOnly: true,
	},
	{
		ID:          "replace.hint.replace",
		Label:       "Replace",
		Description: "replace the current match",
		Category:    "Find",
		HintKey:     "Enter",
		DisplayOnly: true,
	},
	{
		ID:          "replace.hint.replace-all",
		Label:       "Replace all",
		Description: "replace every match in the file",
		Category:    "Find",
		HintKey:     ReplaceAllChord,
		DisplayOnly: true,
	},
	{
		ID:          "editor.close",
		Label:       "Close tab",
		Description: "close the active editor tab as the contextual back action",
		Category:    "Editor",
		HintKey:     "Esc",
		DisplayOnly: true,
	},
	{
		ID:          "focus.tab.next",
		Label:       "Next",
		Category:    "Focus",
		HintKey:     "Tab",
		DisplayOnly: true,
	},
	{
		ID:          "focus.tab.previous",
		Label:       "Previous",
		Category:    "Focus",
		HintKey:     "Shift+Tab",
		DisplayOnly: true,
	},
	{
		ID:          "panel.previous",
		Label:       "Prev panel",
		Category:    "Panel",
		HintKey:     "Ctrl+[",
		DisplayOnly: true,
	},
	{
		ID:          "panel.next",
		Label:       "Next panel",
		Category:    "Panel",
		HintKey:     "Ctrl+]",
		DisplayOnly: true,
	},
	{
		ID:          "panel.close",
		Label:       "Back",
		Category:    "Panel",
		HintKey:     "Esc",
		DisplayOnly: true,
	},
	{
		ID:          "tabbar.previous",
		Label:       "Navigate",
		Category:    "Tabs",
		HintKey:     "←",
		DisplayOnly: true,
	},
	{
		ID:          "tabbar.next",
		Label:       "Navigate",
		Category:    "Tabs",
		HintKey:     "→",
		DisplayOnly: true,
	},
	{
		ID:          "tabbar.select",
		Label:       "Select",
		Category:    "Tabs",
		HintKey:     "Enter",
		DisplayOnly: true,
	},
	{
		ID:          "tabbar.unfocus",
		Label:       "Unfocus",
		Category:    "Tabs",
		HintKey:     "Esc",
		DisplayOnly: true,
	},
	{
		ID:          "list.open",
		Label:       "Open",
		Category:    "List",
		HintKey:     "Enter",
		DisplayOnly: true,
	},
	{
		ID:          "list.navigate",
		Label:       "Navigate",
		Category:    "List",
		HintKey:     "↑↓",
		DisplayOnly: true,
	},
	{
		ID:          "list.preview.navigate",
		Label:       "Preview",
		Category:    "Search",
		HintKey:     "↑↓",
		DisplayOnly: true,
	},
	{
		ID:          "list.open.mouse",
		Label:       "Open",
		Category:    "List",
		HintKey:     "Double-click",
		DisplayOnly: true,
	},
	{
		ID:          "overlay.close",
		Label:       "Close",
		Category:    "Overlay",
		HintKey:     "Esc",
		DisplayOnly: true,
	},
	{
		ID:          "search.regex.toggle",
		Label:       "Regex",
		Category:    "Search",
		HintKey:     "Ctrl+R",
		DisplayOnly: true,
	},
	{
		ID:          "launcher.filter",
		Label:       "Search",
		Category:    "Launcher",
		HintKey:     "/",
		DisplayOnly: true,
	},
	{
		ID:          "launcher.filter.clear",
		Label:       "Clear",
		Category:    "Launcher",
		HintKey:     "Esc",
		DisplayOnly: true,
	},
	{
		ID:           "input.history",
		Label:        "History",
		Category:     "Chat",
		FocusContext: "chat",
		HintKey:      "↑↓",
		DisplayOnly:  true,
	},
	{
		ID:           "input.cancel",
		Label:        "Cancel",
		Category:     "Chat",
		FocusContext: "chat",
		HintKey:      "Esc",
		DisplayOnly:  true,
	},
	{ID: "view.activity.workspaces", Label: "Switch Workspace", Description: "open a recent workspace or a new folder", Category: "View"},
	{ID: "pane.split-left", Label: "Split Left", Description: "show this file again in a new pane on the left; other tabs get an empty pane", Category: "View", Contextual: true},
	{ID: "pane.split-up", Label: "Split Up", Description: "show this file again in a new pane above; other tabs get an empty pane", Category: "View", Contextual: true},
	{ID: "pane.split-layout", Label: "Split Containing Layout…", Description: "choose this pane, a containing layout, or the entire layout, then an edge", Category: "View", Contextual: true},
	{ID: "pane.arrange", Label: "Move Tab Beside a Pane…", Description: "move this tab beside any pane or layout subtree, on any of four edges", Category: "Tabs", Contextual: true},
	{ID: "pane.split-right", Label: "Split Right", Description: "show this file again in a new pane on the right; other tabs get an empty pane", Category: "View", Bindings: []KeyBinding{{Key: "ctrl+alt+l"}, {Key: "ctrl+alt+right"}, {Key: "ctrl+\\"}}, HintKey: "Ctrl+Alt+L", Contextual: true},
	{ID: "pane.split-down", Label: "Split Down", Description: "show this file again in a new pane below; other tabs get an empty pane", Category: "View", Bindings: []KeyBinding{{Key: "ctrl+alt+d"}, {Key: "ctrl+alt+down"}}, HintKey: "Ctrl+Alt+D", Contextual: true},
	{ID: "pane.split-agent-right", Label: "Split Right with Agent", Description: "open the last agent beside this tab, or start a session there", Category: "View", Contextual: true},
	{ID: "pane.split-agent-down", Label: "Split Down with Agent", Description: "open the last agent below this tab, or start a session there", Category: "View", Contextual: true},
	{ID: "pane.split-file-right", Label: "Split Right with File", Description: "open the last file beside this tab, or choose one", Category: "View", Contextual: true},
	{ID: "pane.split-file-down", Label: "Split Down with File", Description: "open the last file below this tab, or choose one", Category: "View", Contextual: true},
	{ID: "pane.open-right", Label: "Open File in Right Pane", Description: "show this file in the pane on the right, or a new split", Category: "Tabs", Contextual: true},
	{ID: "pane.open-left", Label: "Open File in Left Pane", Description: "show this file in the pane on the left, or a new split", Category: "Tabs", Contextual: true},
	{ID: "pane.open-up", Label: "Open File in Pane Above", Description: "show this file in the pane above, or a new split", Category: "Tabs", Contextual: true},
	{ID: "pane.open-down", Label: "Open File in Pane Below", Description: "show this file in the pane below, or a new split", Category: "Tabs", Contextual: true},
	{ID: "pane.move-right", Label: "Move Tab Right", Description: "into the pane on the right, or a new split", Category: "Tabs", Contextual: true},
	{ID: "pane.move-left", Label: "Move Tab Left", Description: "into the pane on the left, or a new split", Category: "Tabs", Contextual: true},
	{ID: "pane.move-up", Label: "Move Tab Up", Description: "into the pane above, or a new split", Category: "Tabs", Contextual: true},
	{ID: "pane.move-down", Label: "Move Tab Down", Description: "into the pane below, or a new split", Category: "Tabs", Contextual: true},
	{ID: "pane.next", Label: "Focus Next Pane", Category: "View", Bindings: []KeyBinding{{Key: "alt+]"}}, HintKey: "Alt+]", Contextual: true},
	{ID: "pane.previous", Label: "Focus Previous Pane", Category: "View", Bindings: []KeyBinding{{Key: "alt+["}}, HintKey: "Alt+[", Contextual: true},
	{ID: "pane.move-next", Label: "Move Tab to Next Pane", Category: "Tabs", Contextual: true},
	{ID: "pane.move-previous", Label: "Move Tab to Previous Pane", Category: "Tabs", Contextual: true},
	{ID: "pane.tab-left", Label: "Move Tab Left in Group", Category: "Tabs", Contextual: true},
	{ID: "pane.tab-right", Label: "Move Tab Right in Group", Category: "Tabs", Contextual: true},
	{ID: "nav.back", Label: "Go Back", Description: "return to the previous place you worked", Category: "Go", Bindings: []KeyBinding{{Key: "alt+left"}}, HintKey: "Alt+Left", Contextual: true},
	{ID: "nav.forward", Label: "Go Forward", Description: "go forward again after Go Back", Category: "Go", Bindings: []KeyBinding{{Key: "alt+right"}}, HintKey: "Alt+Right", Contextual: true},
	{ID: "pane.merge-all", Label: "Merge All Panes", Description: "keep all tabs in the focused group", Category: "View", Contextual: true},
	{ID: "pane.close", Label: "Close Empty Pane", Category: "View", Contextual: true},
	{ID: "pane.grow", Label: "Grow Pane", Category: "View", Bindings: []KeyBinding{{Key: "ctrl+alt+="}}, HintKey: "Ctrl+Alt+=", Contextual: true},
	{ID: "pane.shrink", Label: "Shrink Pane", Category: "View", Bindings: []KeyBinding{{Key: "ctrl+alt+-"}}, HintKey: "Ctrl+Alt+-", Contextual: true},
	{ID: "pane.open-file", Label: "Open File in Pane", Category: "File", Contextual: true},
	{ID: "pane.new-session", Label: "New Session in Pane", Category: "Agent", Bindings: []KeyBinding{{Key: "ctrl+alt+n"}}, HintKey: "Ctrl+Alt+N", Contextual: true},
}
