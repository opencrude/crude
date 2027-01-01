package ui

import (
	"strconv"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/tui/fileicons"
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
	Label        string     // display label (e.g. "Find in Files")
	Description  string     // short description for palette/help
	Icon         ActionIcon // palette icon in both icon sets; see ActionIcon
	Category     string     // grouping label (e.g. "File", "Tools")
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

// ActionIcon pairs a plain label or ASCII mark with a Nerd Font glyph.
// Palette commands always supply both, with a single character for Text.
type ActionIcon struct {
	Text, Nerd string
}

// Count places the number before the glyph. Its right overhang goes into
// the gap between badges instead of colliding with the first digit.
func (icon ActionIcon) Count(nerd bool, digits string) string {
	return digits + icon.ForFont(nerd && icon.Nerd != "")
}

// Prefix adds an optional glyph to an already descriptive label.
func (icon ActionIcon) Prefix(nerd bool, label string) string {
	if nerd && icon.Nerd != "" {
		return IconText(icon.Nerd, label)
	}
	return label
}

// IconText puts an icon before a word. The font draws many icons into the next
// cell, so these get a second space: the gap that a person sees stays the same.
func IconText(icon, label string) string {
	if icon == "" {
		return label
	}
	return icon + IconSpace(icon) + label
}

// IsIcon reports whether s is one glyph of the icon font.
func IsIcon(s string) bool {
	r, size := utf8.DecodeRuneInString(s)
	return size > 0 && size == len(s) && (r >= 0xe000 && r < 0xf900 || r >= 0xf0000 && r < 0xf1b00)
}

// IconSpace is the space between an icon and the word after it.
func IconSpace(icon string) string {
	if fileicons.IsWide(icon) {
		return "  "
	}
	return " "
}

// ForFont selects the Nerd Font glyph or the plain alternative. Leave Text
// empty for an icon next to a label that already names the action.
func (icon ActionIcon) ForFont(nerd bool) string {
	if nerd {
		return icon.Nerd
	}
	return icon.Text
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

// IsShortcutLabel reports whether s is only a keyboard shortcut as
// FormatShortcut writes it, such as "Ctrl+Alt+N", "F2" or a chord of steps
// like "Ctrl+K Ctrl+C", with alternatives joined by " · ". A touch menu
// leaves such a hint out: a finger has no keyboard. Other details, such as
// a choice or a count, stay.
func IsShortcutLabel(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for alternative := range strings.SplitSeq(s, " · ") {
		steps := strings.Fields(alternative)
		if len(steps) == 0 {
			return false
		}
		for _, step := range steps {
			if !shortcutStep(step) {
				return false
			}
		}
	}
	return true
}

// shortcutStep reports whether step is one key press: modifiers joined by
// "+" before a key, or a named or function key alone.
func shortcutStep(step string) bool {
	key, mods := step, []string(nil)
	if i := strings.LastIndex(step[:max(0, len(step)-1)], "+"); i >= 0 {
		key, mods = step[i+1:], strings.Split(step[:i], "+")
	}
	for _, mod := range mods {
		if !shortcutModifierNames[mod] {
			return false
		}
	}
	switch {
	case shortcutKeys[key] || functionKey(key):
		return true
	case len(mods) > 0:
		return utf8.RuneCountInString(key) == 1
	}
	return false
}

var shortcutModifierNames = map[string]bool{"Ctrl": true, "Alt": true, "Shift": true, "Cmd": true, "Super": true, "Meta": true, "Opt": true, "Option": true}

var shortcutKeys = map[string]bool{
	"Enter": true, "Esc": true, "Escape": true, "Tab": true, "Space": true, "Backspace": true, "Delete": true, "Del": true,
	"Insert": true, "Home": true, "End": true, "PgUp": true, "PgDn": true, "PageUp": true, "PageDown": true,
	"Up": true, "Down": true, "Left": true, "Right": true, "↑": true, "↓": true, "←": true, "→": true,
}

// functionKey reports F1 to F24.
func functionKey(key string) bool {
	if len(key) < 2 || key[0] != 'F' {
		return false
	}
	n, err := strconv.Atoi(key[1:])
	return err == nil && n >= 1 && n <= 24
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
		Label:       "New Chat",
		Icon:        ActionIcon{Text: "+", Nerd: AddIcon.Nerd},
		Description: "start a new chat in this window",
		Category:    "Session",
	},
	{ID: "agent.newIncognito", Label: "New Incognito Chat", Icon: ActionIcon{Text: "J", Nerd: "\uef07"}, Description: "start a chat that keeps no memory and no saved prompts", Category: "Session"},
	{ID: "agent.newWith", Label: "New Chat With…", Icon: ActionIcon{Text: "B", Nerd: PersonIcon.Nerd}, Description: "choose the agent that leads a new chat", Category: "Session"},
	{ID: "agent.options", Label: "Agent Controls", Icon: ActionIcon{Text: "⊟", Nerd: "\uf1de"}, Description: "choose session access, account, model and reasoning effort", Category: "Session"},
	{ID: "agent.restore", Label: "Open a Chat…", Icon: ActionIcon{Text: "y", Nerd: HistoryIcon.Nerd}, Description: "open a minimized or earlier chat", Category: "Session"},
	{
		ID:          "agents.previous",
		Label:       "Previous Chats",
		Icon:        ActionIcon{Text: "@", Nerd: HistoryIcon.Nerd},
		Description: "show and reopen earlier chats",
		Category:    "Session",
		// Opens Chats on the earlier chats. Ctrl+Alt+S: free of
		// collisions with palette (Ctrl+Alt+P), find (Ctrl+Alt+F), sidebar
		// (Ctrl+B), composer (Alt+C), save (Ctrl+S editor-only), and quit
		// (Ctrl+Q).
		Bindings: []KeyBinding{
			{Key: "ctrl+alt+s"},
			{Key: "ctrl+alt+S"},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 's'},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'S'},
		},
		HintKey: "Ctrl+Alt+S",
	},
	{
		ID:          "file.attach",
		Label:       "Attach File",
		Icon:        ActionIcon{Text: "&", Nerd: "\uf0c6"},
		Description: "attach a file to the next prompt",
		Category:    "Session",
		Bindings:    []KeyBinding{{Key: "ctrl+p"}},
		HintKey:     "Ctrl+P",
	},
	{ID: "board.browse", Label: "Agent Board", Icon: ActionIcon{Text: "=", Nerd: "\uf01c"}, Description: "read messages between agents without waking them", Category: "Session"},
	{
		ID:          "memory.browse",
		Label:       "Workspace Memory",
		Icon:        ActionIcon{Text: "*", Nerd: MemoryIcon.Nerd},
		Description: "browse, pin, and forget durable agent memories",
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
		ID:          "voice.talk",
		Label:       "Talk with Agent",
		Icon:        ActionIcon{Text: "»", Nerd: "\uf095"},
		Description: "speak with the agent of the active tab; with push to talk, end your turn",
		Category:    "Session",
		// Ctrl+Alt+V: V for voice, free of the other Ctrl+Alt shortcuts.
		Bindings: []KeyBinding{
			{Key: "ctrl+alt+v"},
			{Key: "ctrl+alt+V"},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'v'},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'V'},
		},
		HintKey: "Ctrl+Alt+V",
	},
	{ID: "voice.choose", Label: "Talk to Another Agent", Icon: ActionIcon{Text: "«", Nerd: "\uf0c0"}, Description: "choose an agent by name for this conversation", Category: "Session"},
	{ID: "voice.settings", Label: "Configure Voice", Icon: ActionIcon{Text: "§", Nerd: "\U000f066a"}, Description: "choose how Crude listens and speaks", Category: "Session"},
	{ID: "voice.dictate", Label: "Dictate", Icon: ActionIcon{Text: "µ", Nerd: "\uf130"}, Description: "speak, and Crude writes your words into the prompt", Category: "Session"},
	{ID: "voice.read", Label: "Read Reply Aloud", Icon: ActionIcon{Text: "›", Nerd: "\uf028"}, Description: "read the last reply aloud", Category: "Session"},
	{ID: "voice.stop", Label: "Stop Voice", Icon: ActionIcon{Text: "×", Nerd: "\uf131"}, Description: "close the microphone and stop speech", Category: "Session"},
	{
		ID:          "app.copyLastAssistant",
		Label:       "Copy Last Reply",
		Icon:        ActionIcon{Text: `"`, Nerd: CopyIcon.Nerd},
		Description: "copy the last assistant reply to the clipboard",
		Category:    "Session",
	},

	// ─── File ────────────────────────────────────────────────────────
	{ID: "file.newBuffer", Label: "New File", Icon: ActionIcon{Text: "n", Nerd: FileIcon.Nerd}, Description: "edit a new file and choose its name when saving", Category: "File"},
	{ID: "file.language", Label: "Change Language", Icon: ActionIcon{Text: "{", Nerd: "\uf121"}, Description: "choose the language that highlights this file", Category: "File"},
	{ID: "file.encoding", Label: "Change Encoding", Icon: ActionIcon{Text: "8", Nerd: "\ueb69"}, Description: "inspect the current encoding or save text with another encoding", Category: "File"},
	{
		ID:           "file.save",
		Icon:         ActionIcon{Text: "4", Nerd: "\uf0c7"},
		Label:        "Save",
		Description:  "save current file",
		Category:     "File",
		FocusContext: "editor",
		Bindings:     []KeyBinding{{Key: "ctrl+s"}},
		HintKey:      "Ctrl+S",
	},
	{
		ID:          "file.new",
		Label:       "Add File to Project",
		Icon:        ActionIcon{Text: "N", Nerd: "\U000f0752"},
		Description: "create a new file in the workspace",
		Category:    "File",
	},
	{
		ID:          "file.close",
		Label:       "Close Tab",
		Icon:        ActionIcon{Text: "x", Nerd: "\uea76"},
		Description: "close the active editor tab",
		Category:    "File",
		Bindings:    []KeyBinding{{Key: "ctrl+w"}},
		HintKey:     "Ctrl+W",
	},
	{
		ID:          "file.revealInTree",
		Label:       "Reveal in Tree",
		Icon:        ActionIcon{Text: "<", Nerd: "\ueb86"},
		Description: "expand the file tree to the active file",
		Category:    "File",
	},
	{
		ID:          "search.project.open",
		Label:       "Find in Files",
		Icon:        ActionIcon{Text: "/", Nerd: "\uf1e5"},
		Description: "search file names and contents",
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
		Icon:        ActionIcon{Text: ":", Nerd: "\U000f021e"},
		Description: "find a file by its name or path",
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
		Icon:        ActionIcon{Text: "%", Nerd: "\ueb3c"},
		Description: "find and replace across the project",
		Category:    "File",
		Bindings: []KeyBinding{
			{Key: "ctrl+alt+h"},
			{Key: "ctrl+alt+H"},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'h'},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'H'},
		},
		HintKey: "Ctrl+Alt+H",
	},
	{ID: "editor.privateRecovery", Label: "Recover Editor Drafts", Icon: ActionIcon{Text: "u", Nerd: "\uf0e2"}, Description: "preview and recover unsaved or discarded editor changes", Category: "File"},

	// ─── Edit ────────────────────────────────────────────────────────
	{ID: "edit.blame", Icon: BranchIcon, Label: "Annotate with Git Blame", Category: "Edit", FocusContext: "editor"},
	{ID: "edit.actions", Icon: ActionIcon{Text: ".", Nerd: "\uf0e7"}, Label: "Editor Actions", Category: "Edit", FocusContext: "editor", Bindings: []KeyBinding{{Key: "alt+/"}}, HintKey: "Alt+/"},
	{
		ID:           "edit.undo",
		Label:        "Undo Typing",
		Description:  "undo the last editor edit",
		Category:     "Edit",
		FocusContext: "editor",
		Bindings:     []KeyBinding{{Key: "ctrl+z"}, {Key: "super+z"}},
		HintKey:      "Ctrl+Z",
	},
	{
		ID:           "edit.redo",
		Label:        "Redo Typing",
		Description:  "redo the last undone editor edit",
		Category:     "Edit",
		FocusContext: "editor",
		Bindings:     []KeyBinding{{Key: "ctrl+y"}, {Key: "ctrl+shift+z"}, {Key: "ctrl+shift+Z"}, {Key: "super+shift+z"}, {Key: "super+shift+Z"}},
		HintKey:      "Ctrl+Y",
	},
	{
		ID:           "edit.find",
		Icon:         ActionIcon{Text: "f", Nerd: "\uf002"},
		Label:        "Find",
		Description:  "search within the current file",
		Category:     "Edit",
		FocusContext: "editor",
		Bindings:     []KeyBinding{{Key: "ctrl+f"}},
		HintKey:      "Ctrl+F",
	},
	{
		ID:           "edit.replace",
		Icon:         ActionIcon{Text: "e", Nerd: ReplaceIcon.Nerd},
		Label:        "Replace",
		Description:  "find and replace within the current file",
		Category:     "Edit",
		FocusContext: "editor",
		Bindings:     []KeyBinding{{Key: "ctrl+h"}},
		HintKey:      "Ctrl+H",
	},
	{
		ID:           "edit.gotoLine",
		Icon:         ActionIcon{Text: "g", Nerd: LinesIcon.Nerd},
		Label:        "Go to Line",
		Description:  "jump to a line in the current file",
		Category:     "Edit",
		FocusContext: "editor",
		Bindings:     []KeyBinding{{Key: "ctrl+g"}},
		HintKey:      "Ctrl+G",
	},
	{
		ID:           "edit.format",
		Icon:         ActionIcon{Text: "1", Nerd: FormatIcon.Nerd},
		Label:        "Format Document",
		Description:  "format the current file with its language formatter",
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
		Icon:         ActionIcon{Text: "2", Nerd: "\uf039"},
		Label:        "Format Project",
		Description:  "format saved project files with each language's formatter",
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
		ID: "view.details", Label: "Details Panel", Icon: DetailsIcon, Category: "View",
		Bindings: []KeyBinding{
			{Key: "ctrl+alt+i"}, {Key: "ctrl+alt+I"},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'i'},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'I'},
		},
		HintKey: "Ctrl+Alt+I",
	},
	{
		ID:          "view.toggle.sidebar",
		Label:       "Toggle Sidebar",
		Icon:        ActionIcon{Text: "|", Nerd: "\uebf3"},
		Description: "show or hide the file tree",
		Category:    "View",
		Bindings:    []KeyBinding{{Key: "ctrl+b"}},
		HintKey:     "Ctrl+B",
	},
	{
		ID:          "view.focus.sidebar",
		Label:       "Focus File Tree",
		Description: "move keyboard focus to the file tree",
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
		Category:    "View",
		Bindings:    []KeyBinding{{Key: "ctrl+shift+e"}, {Mod: tea.ModCtrl | tea.ModShift, Code: 'e'}},
		HintKey:     "Ctrl+Shift+E",
		Contextual:  true,
	},
	{
		ID:          "view.activity.agents",
		Label:       "Chats",
		Description: "show your chats in the sidebar",
		Category:    "View",
		Bindings:    []KeyBinding{{Key: "ctrl+shift+a"}, {Mod: tea.ModCtrl | tea.ModShift, Code: 'a'}},
		HintKey:     "Ctrl+Shift+A",
		Contextual:  true,
	},
	{
		ID: "view.jobs", Label: "Background Jobs", Icon: ActionIcon{Text: "▤", Nerd: JobsIcon.Nerd},
		Description: "inspect workspace commands, output and progress", Category: "View",
	},
	{ID: "terminal.picker",
		Label:       "Select Terminal",
		Icon:        ActionIcon{Text: "T", Nerd: "\uf0c9"},
		Description: "select a docked or floating terminal without changing the sidebar",
		Category:    "View",
		// GTK consumes Ctrl+Shift+U for Unicode input before the terminal
		// sees it. Keep it as an alias on hosts that do deliver it.
		Bindings: []KeyBinding{{Key: "ctrl+alt+u"}, {Mod: tea.ModCtrl | tea.ModAlt, Code: 'u'}, {Key: "ctrl+shift+u"}, {Mod: tea.ModCtrl | tea.ModShift, Code: 'u'}},
		HintKey:  "Ctrl+Alt+U",
	},
	{
		ID:          "view.activity.git",
		Label:       "Source Control",
		Icon:        ActionIcon{Text: "G", Nerd: BranchIcon.Nerd},
		Description: "stage, commit and preview changes in the Git panel",
		Category:    "Git",
		Bindings: []KeyBinding{
			{Key: "ctrl+alt+g"},
			{Key: "ctrl+alt+G"},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'g'},
			{Mod: tea.ModCtrl | tea.ModAlt, Code: 'G'},
		},
		HintKey: "Ctrl+Alt+G",
	},
	{ID: "git.review", Label: "Review All Changes", Icon: ActionIcon{Text: "-", Nerd: "\ueae1"}, Description: "every changed file as one scrollable diff in the main area", Category: "Git"},
	{ID: "git.history", Label: "Git History", Icon: ActionIcon{Text: "H", Nerd: CommitIcon.Nerd}, Description: "browse recent commits and their changes in the Git panel", Category: "Git"},
	{ID: "git.conflicts", Label: "Resolve Conflicts", Icon: ActionIcon{Text: "≠", Nerd: MergeIcon.Nerd}, Description: "choose the text to keep in each file with a conflict", Category: "Git"},
	{ID: "git.lfs.install", Label: "Set Up Git LFS", Icon: ActionIcon{Text: "L", Nerd: "\U000f03d6"}, Description: "configure large file filters and hooks for this repository", Category: "Git"},
	{ID: "git.lfs.pull", Label: "Download Git LFS Files", Icon: ActionIcon{Text: "l", Nerd: "\uf0ed"}, Description: "download large file content for the current checkout", Category: "Git"},
	{ID: "markdown.preview", Label: "Markdown Preview", Icon: ActionIcon{Text: "m", Nerd: "\ueb2f"}, Description: "show the rendered Markdown, Typst or SVG", Category: "View"},
	{ID: "markdown.split", Label: "Markdown Side by Side", Icon: ActionIcon{Text: "M", Nerd: "\uf0db"}, Description: "show the Markdown, Typst or SVG source beside its preview", Category: "View"},
	{ID: "markdown.source", Label: "Markdown Source", Icon: ActionIcon{Text: "`", Nerd: "\U000f0354"}, Description: "show the Markdown, Typst or SVG source", Category: "View"},
	{ID: "markdown.cycle", Label: "Next View", Description: "switch between preview, side by side and source", Category: "View",
		FocusContext: "editor", Bindings: []KeyBinding{{Key: "alt+v"}, {Mod: tea.ModAlt, Code: 'v'}}, HintKey: "Alt+V"},
	{ID: "chat.compact", Label: "Compact Chat View", Icon: ActionIcon{Text: "z", Nerd: "\ueaf5"}, Description: "fold the work of an agent into one line that opens", Category: "View"},
	{ID: "chat.full", Label: "Full Chat View", Icon: ActionIcon{Text: "Z", Nerd: "\ueb73"}, Description: "show each call of an agent as it runs", Category: "View"},
	{ID: "settings.accounts", Label: "Manage Accounts", Icon: ActionIcon{Text: "A", Nerd: PersonIcon.Nerd}, Description: "open Accounts in Settings", Category: "App"},
	{ID: "settings.skills", Label: "Manage Skills", Icon: ActionIcon{Text: "\\", Nerd: SkillsIcon.Nerd}, Description: "open Skills in Settings", Category: "App"},
	{ID: "settings.mcp", Label: "Manage MCP Servers", Icon: ActionIcon{Text: "C", Nerd: MCPIcon.Nerd}, Description: "open MCP in Settings", Category: "App"},
	{ID: "capabilities.pick", Label: "Session Skills", Icon: ActionIcon{Text: "K", Nerd: SkillsIcon.Nerd}, Description: "change the skill switches for this session", Category: "Session"},
	{ID: "capabilities.pick.mcp", Label: "Session MCP Servers", Icon: ActionIcon{Text: "k", Nerd: MCPIcon.Nerd}, Description: "change the MCP switches for this session", Category: "Session"},
	{ID: "workspace.panel.hide", Label: "Hide Panel", Description: "hide the panel without stopping processes or deleting drafts", Category: "View", Bindings: []KeyBinding{{Key: "ctrl+alt+j"}, {Mod: tea.ModCtrl | tea.ModAlt, Code: 'j'}}, HintKey: "Ctrl+Alt+J", Contextual: true},
	{ID: "workspace.panel.tab", Label: "Open Panel as Tab", Description: "move the visible dock panel into the main tabs, like a file or agent", Category: "View", Contextual: true},
	{ID: "workspace.panel.window", Label: "Open Panel as Window", Description: "move the visible dock panel into its own movable window", Category: "View", Contextual: true},
	{ID: "tab.window", Label: "Open Tab in Window", Description: "move the focused tab into its own movable, resizable window", Category: "View", Contextual: true},
	{
		ID:          "terminal.new",
		Label:       "New Terminal",
		Icon:        ActionIcon{Text: "t", Nerd: "\uebca"},
		Description: "open a new terminal tab",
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
		Icon:        TerminalIcon,
		Description: "focus the last terminal or open a new one",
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
		Icon:        ActionIcon{Text: "]", Nerd: "\ueb10"},
		Description: "copy, paste, take input control or move the current terminal",
		Category:    "View",
	},
	{
		ID:          "status.overview",
		Label:       "Workspace Panel",
		Icon:        ActionIcon{Text: "s", Nerd: WorkspaceIcon.Nerd},
		Description: "show or hide notices, jobs, agents, cost and storage",
		Category:    "View",
	},
	{ID: "workspace.cost", Label: "Workspace Cost", Icon: ActionIcon{Text: "0", Nerd: UsageIcon.Nerd}, Description: "see the cost and use of each day and model", Category: "View"},
	{ID: "workspace.storage", Label: "Workspace Storage", Icon: ActionIcon{Text: "5", Nerd: StorageIcon.Nerd}, Description: "see what uses disk space and remove it", Category: "View"},

	// ─── Tabs ────────────────────────────────────────────────────────
	{
		ID:          "tabs.next",
		Label:       "Next Tab",
		Description: "switch to the next editor tab",
		Category:    "Tabs",
		Bindings:    []KeyBinding{{Key: "ctrl+]"}},
		HintKey:     "Ctrl+]",
		Contextual:  true,
	},
	{
		ID:          "tabs.previous",
		Label:       "Previous Tab",
		Description: "switch to the previous editor tab",
		Category:    "Tabs",
		Bindings:    []KeyBinding{{Key: "ctrl+["}},
		HintKey:     "Ctrl+[",
		Contextual:  true,
	},

	// ─── Agent ───────────────────────────────────────────────────────

	// ─── Tools (LSP, Composer, Settings, Safety) ─────────────────────
	{ID: "remote.connect", Label: "Connect to Remote", Icon: ActionIcon{Text: "(", Nerd: "\uf233"}, Description: "open saved remote connections and add a destination", Category: "App"},
	{ID: "remote.switch", Label: "Switch Backend", Icon: ActionIcon{Text: ")", Nerd: "\U000f04e1"}, Description: "choose this computer or a saved remote connection", Category: "App"},
	{ID: "remote.add", Label: "Add a Computer", Icon: ActionIcon{Text: "a", Nerd: ComputerIcon.Nerd}, Description: "pair with another computer from its pairing link", Category: "App"},
	{ID: "remote.pair", Label: "Use My Phone", Icon: ActionIcon{Text: "}", Nerd: PhoneIcon.Nerd}, Description: "let a phone or another computer connect to this one", Category: "App"},
	{ID: "remote.health", Label: "Connection Details", Icon: ActionIcon{Text: "[", Nerd: "\uf012"}, Description: "show the connection this window uses", Category: "App"},
	{
		ID:          "settings.open",
		Label:       "Application Settings",
		Icon:        ActionIcon{Text: "S", Nerd: fileicons.SettingsGear},
		Description: "theme, editor, language servers, fonts and accounts for every workspace",
		Category:    "App",
		Bindings:    []KeyBinding{{Key: "ctrl+,"}},
		HintKey:     "Ctrl+,",
	},
	{
		ID:          "settings.workspace",
		Label:       "Workspace Settings",
		Icon:        ActionIcon{Text: "W", Nerd: "\uf085"},
		Description: "project overrides on top of application settings",
		Category:    "App",
	},
	{
		ID:          "lsp.outline",
		Label:       "Go to Symbol",
		Icon:        ActionIcon{Text: "#", Nerd: "\uf1b2"},
		Description: "jump to a function or class in this file",
		Category:    "File",
		Bindings:    []KeyBinding{{Key: "alt+o"}},
		HintKey:     "Alt+O",
	},
	{ID: "lsp.hover", Label: "Symbol Documentation", Description: "show documentation for the symbol at the cursor", Category: "Tools", HintKey: "Alt+K", Contextual: true},
	{ID: "lsp.definition", Icon: ActionIcon{Text: "D", Nerd: GoToIcon.Nerd}, Label: "Go to Definition", Description: "go to where the symbol at the cursor is defined",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+."}}, HintKey: "Alt+."},
	{ID: "lsp.typeDefinition", Icon: ActionIcon{Text: "Y", Nerd: "\uf02c"}, Label: "Go to Type Definition", Description: "go to the type of the symbol at the cursor",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+t"}}, HintKey: "Alt+T"},
	{ID: "lsp.implementation", Icon: ActionIcon{Text: "j", Nerd: "\uf0e8"}, Label: "Go to Implementation", Description: "choose an implementation of the symbol at the cursor",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+m"}}, HintKey: "Alt+M"},
	{ID: "lsp.references", Icon: ActionIcon{Text: "3", Nerd: "\uf0c1"}, Label: "Find References", Description: "list every place that uses the symbol at the cursor",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+;"}}, HintKey: "Alt+;"},
	{ID: "lsp.signature", Label: "Parameter Information", Description: "show the parameters of the call at the cursor",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+i"}, {Key: "ctrl+shift+space"}}, HintKey: "Alt+I"},
	{ID: "plan.evidence", Label: "Review Plan Evidence", Icon: ActionIcon{Text: ";", Nerd: "\uf0c3"}, Description: "read the tests and results recorded for a plan revision", Category: "Session"},
	{ID: "plan.review", Label: "Review Plan", Icon: ActionIcon{Text: "?", Nerd: PlanIcon.Nerd}, Description: "open the session's newest proposed plan to edit it and add comments", Category: "Session"},
	{ID: "plan.send", Label: "Send Plan Comments", Icon: ActionIcon{Text: "^", Nerd: "\uf1d8"}, Description: "send your comments and edits so the agent revises the plan", Category: "Session"},
	{ID: "plan.implement", Label: "Implement Plan", Icon: ActionIcon{Text: "!", Nerd: "\uf04b"}, Description: "turn Plan mode off and implement the plan as you see it", Category: "Session"},
	{ID: "plan.addComment", Icon: ActionIcon{Text: "P", Nerd: "\uf27a"}, Label: "Add Comment", Description: "comment on the selected plan text, or edit the comment at the caret",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "ctrl+alt+c"}, {Mod: tea.ModCtrl | tea.ModAlt, Code: 'c'}}, HintKey: "Ctrl+Alt+C"},
	{ID: "plan.nextComment", Icon: ActionIcon{Text: "v", Nerd: "\uf063"}, Label: "Next Comment", Description: "go to the next comment in the plan",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+f9"}}, HintKey: "Alt+F9"},
	{ID: "plan.previousComment", Icon: ActionIcon{Text: "X", Nerd: "\uf062"}, Label: "Previous Comment", Description: "go to the previous comment in the plan",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "shift+alt+f9"}, {Key: "alt+shift+f9"}}, HintKey: "Shift+Alt+F9"},
	{ID: "ai.ask", Icon: ActionIcon{Text: "Q", Nerd: AskIcon.Nerd}, Label: "Ask Crude", Description: "ask about the code in the chat beside it",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: AskCrudeKey}}, HintKey: "Ctrl+K"},
	{ID: "ai.suggest", Icon: ActionIcon{Text: "V", Nerd: ErrandIcon.Nerd}, Label: "Ask Errand for a Suggestion", Description: "suggest the next edit at the caret",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+\\"}}, HintKey: "Alt+\\"},
	{ID: "lsp.codeActions", Icon: ActionIcon{Text: "_", Nerd: LightbulbIcon.Nerd}, Label: "Code Actions", Description: "show fixes and changes for the code at the cursor",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: CodeActionsChord}}, HintKey: CodeActionsChord},
	{ID: "settings.languageServers", Label: "Manage Language Servers", Icon: ActionIcon{Text: "F", Nerd: "\uf0ad"}, Description: "start, stop, restart or rank each server in Language Tools", Category: "App"},
	{ID: "settings.proxy", Label: "Configure Proxy", Icon: ActionIcon{Text: ">", Nerd: "\uf074"}, Description: "choose how this workspace reaches the network", Category: "App"},
	{ID: "lsp.restart", Label: "Restart Language Servers", Icon: ActionIcon{Text: "r", Nerd: "\U000f0709"}, Description: "restart every language server in this workspace", Category: "App"},
	{ID: "lsp.inlayInspect", Label: "Inspect Inlay Hints", Description: "read the inline hints of this file",
		Category: "Tools", FocusContext: "editor", Contextual: true, Bindings: []KeyBinding{{Key: "alt+j"}}, HintKey: "Alt+J"},
	{ID: "lsp.inlayShow", Label: "Show Inlay Hints", Icon: ActionIcon{Text: "i", Nerd: "\uf06e"}, Description: "show inline hints in this editor",
		Category: "View"},
	{ID: "lsp.inlayHide", Label: "Hide Inlay Hints", Icon: ActionIcon{Text: "h", Nerd: "\uf070"}, Description: "hide inline hints in this editor",
		Category: "View"},
	{ID: "lsp.inlayRefresh", Label: "Refresh Inlay Hints", Icon: ActionIcon{Text: ",", Nerd: "\uf021"}, Description: "update the inline hints for the visible lines",
		Category: "View"},
	{ID: "lsp.problems", Label: "Problems", Icon: ProblemsIcon, Description: "show errors and warnings in the workspace", Category: "View"},

	// ─── System (sessions, undo, theme, copy) ────────────────────────
	{
		ID:          "performance.open",
		Label:       "Performance",
		Icon:        PerformanceIcon,
		Description: "live UI, core, agent and service performance with a diagnosis",
		Category:    "View",
	},
	{ID: "prompt.history", Label: "Prompt History", Icon: ActionIcon{Text: "“", Nerd: HistoryIcon.Nerd}, Description: "find a prompt you sent before and use it again", Category: "Session"},
	{
		ID:          "history.open",
		Label:       "Local History",
		Icon:        ActionIcon{Text: "~", Nerd: HistoryIcon.Nerd},
		Description: "browse workspace snapshots and restore previews",
		Category:    "File",
	},
	{ID: "notifications.test", Label: "Test Desktop Notification", Icon: ActionIcon{Text: "b", Nerd: "\uf0f3"}, Description: "show a sample desktop notification now to check the system settings", Category: "View"},
	{ID: "update.check", Label: "Check for Updates", Icon: ActionIcon{Text: "U", Nerd: "\uf019"}, Description: "look for a newer Crude release now", Category: "App"},
	{ID: "update.restart", Label: "Restart to Update", Icon: ActionIcon{Text: "R", Nerd: "\uf135"}, Description: "restart Crude into the installed update when agents finish", Category: "App"},
	{ID: "app.reportBug", Label: "Report a Bug", Icon: BugIcon, Description: "describe a problem and open it on Crude's GitHub, with diagnostics if you choose", Category: "App"},
	{ID: "diagnostics.report", Label: "Save Diagnostics Report", Icon: ActionIcon{Text: "d", Nerd: "\U000f0215"}, Description: "save one zip of logs, crash reports and state to send with a bug report", Category: "App"},
	{ID: "history.snapshot", Label: "Snapshot Workspace", Icon: ActionIcon{Text: "o", Nerd: "\uf030"}, Description: "capture the current workspace state now", Category: "File"},
	{
		ID:          "app.toggleTheme",
		Label:       "Next Theme",
		Icon:        ActionIcon{Text: "c", Nerd: "\uf042"},
		Description: "cycle through theme presets",
		Category:    "App",
	},
	{
		ID:          "app.quit",
		Label:       "Quit",
		Icon:        ActionIcon{Text: "q", Nerd: "\uf08b"},
		Description: "close the active window or tab, then quit",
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
	{ID: "view.activity.workspaces", Label: "Switch Workspace", Icon: ActionIcon{Text: "w", Nerd: OpenFolderIcon.Nerd}, Description: "open a recent workspace or a new folder", Category: "View"},
	{ID: "pane.split-left", Label: "Split Left", Description: "show this file again in a new pane on the left; other tabs get an empty pane", Category: "View", Contextual: true},
	{ID: "pane.split-up", Label: "Split Up", Description: "show this file again in a new pane above; other tabs get an empty pane", Category: "View", Contextual: true},
	{ID: "pane.split-layout", Label: "Split Containing Layout…", Description: "choose this pane, a containing layout, or the entire layout, then an edge", Category: "View", Contextual: true},
	{ID: "pane.arrange", Label: "Move Tab Beside a Pane…", Description: "move this tab beside any pane or layout subtree, on any of four edges", Category: "Tabs", Contextual: true},
	{ID: "pane.split-right", Label: "Split Right", Description: "show this file again in a new pane on the right; other tabs get an empty pane", Category: "View", Bindings: []KeyBinding{{Key: "ctrl+alt+l"}, {Key: "ctrl+alt+right"}, {Key: "ctrl+\\"}}, HintKey: "Ctrl+Alt+L", Contextual: true},
	{ID: "pane.split-down", Label: "Split Down", Description: "show this file again in a new pane below; other tabs get an empty pane", Category: "View", Bindings: []KeyBinding{{Key: "ctrl+alt+d"}, {Key: "ctrl+alt+down"}}, HintKey: "Ctrl+Alt+D", Contextual: true},
	{ID: "pane.split-agent-right", Label: "Split Right with Chat", Description: "open the last chat beside this tab, or start one there", Category: "View", Contextual: true},
	{ID: "pane.split-agent-down", Label: "Split Down with Chat", Description: "open the last chat below this tab, or start one there", Category: "View", Contextual: true},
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
	{
		ID: "pane.open-file", Label: "Open File", Category: "File",
		Description: "open a file in this pane, inside or outside the workspace",
		Icon:        ActionIcon{Text: "O", Nerd: OpenFileIcon.Nerd},
		// Ctrl+O is the familiar Open File chord. Keep it a plain key
		// binding: a modifier fallback would also match the editor's
		// Ctrl+Alt+O.
		Bindings: []KeyBinding{{Key: "ctrl+o"}},
		HintKey:  "Ctrl+O",
	},
	{ID: "pane.new-session", Label: "New Chat in Pane", Category: "Agent", Bindings: []KeyBinding{{Key: "ctrl+alt+n"}}, HintKey: "Ctrl+Alt+N", Contextual: true},
}
