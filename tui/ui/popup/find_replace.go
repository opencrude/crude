package popup

import (
	"crude/tui/ui"
)

// FindReplaceState holds the live UI state of the find/replace popup
// that floats above the active editor tab. The popup re-reads this
// each time it renders, so changes from the keyboard (typing a new
// query, toggling an option) show up immediately on the next frame.
//
// Editing is backed by ui.TextEdit (shared rune-safe engine). Paint
// uses WindowFrame + ui.TextField via BuildFindReplaceFrame with
// value/cursor sync from these editors.
type FindReplaceState struct {
	// ReplaceMode is true when the replace field is shown (Ctrl+H).
	// When false, only the find field is visible, keeping the popup
	// compact for users who never use replace.
	ReplaceMode bool

	// FocusedField is 0 for find, 1 for replace. Used to draw a
	// highlight around whichever field is currently active.
	FocusedField int

	// findEdit and replaceEdit are the underlying text engines.
	findEdit    *ui.TextEdit
	replaceEdit *ui.TextEdit

	// Toggles
	CaseSensitive bool
	WholeWord     bool
	Regex         bool

	// Match info
	MatchCount int
	CurrentIdx int // -1 if no matches
	Error      string

	// OnChange fires when the user types in the find field, toggles
	// an option, or navigates. The caller (App) forwards these to
	// the active editor and triggers a re-render of the buffer.
	OnChange func()

	// OnNext / OnPrev fire on F3 / Shift+F3 (or Enter / Shift+Enter).
	OnNext func()
	OnPrev func()

	// OnReplace fires when the user presses Enter while focused on
	// the replace field, replacing the current match.
	OnReplace func()
	// OnReplaceAll fires on Ctrl+Alt+Enter from anywhere in the popup.
	OnReplaceAll func()
	// OnClose fires on Esc.
	OnClose func()
}

func (st *FindReplaceState) ensureFindEdit() *ui.TextEdit {
	if st == nil {
		return nil
	}
	if st.findEdit == nil {
		st.findEdit = ui.NewTextEdit()
	}
	return st.findEdit
}

func (st *FindReplaceState) ensureReplaceEdit() *ui.TextEdit {
	if st == nil {
		return nil
	}
	if st.replaceEdit == nil {
		st.replaceEdit = ui.NewTextEdit()
	}
	return st.replaceEdit
}

// Query returns the current find query.
func (st *FindReplaceState) Query() string {
	if st == nil {
		return ""
	}
	return st.ensureFindEdit().Value()
}

// Replace returns the current replace text.
func (st *FindReplaceState) Replace() string {
	if st == nil {
		return ""
	}
	return st.ensureReplaceEdit().Value()
}

// SetQuery replaces the find query and moves the cursor to the end.
// The OnChange callback (if set) is NOT called by this setter;
// callers that want to recompute matches should invoke OnChange
// themselves after the assignment.
func (st *FindReplaceState) SetQuery(q string) {
	if st == nil {
		return
	}
	st.ensureFindEdit().SetValue(q)
}

// SetReplace replaces the replace text.
func (st *FindReplaceState) SetReplace(r string) {
	if st == nil {
		return
	}
	st.ensureReplaceEdit().SetValue(r)
}

// SetOptions updates the case/wholeword/regex flags. Recomputing
// matches is the caller's responsibility.
func (st *FindReplaceState) SetOptions(caseSensitive, wholeWord, regex bool) {
	if st == nil {
		return
	}
	st.CaseSensitive = caseSensitive
	st.WholeWord = wholeWord
	st.Regex = regex
}

// FindEdit returns the find field's TextEdit. Used by the viewmodel's
// key dispatcher to delegate text-editing keys.
func (st *FindReplaceState) FindEdit() *ui.TextEdit {
	return st.ensureFindEdit()
}

// ReplaceEdit returns the replace field's TextEdit.
func (st *FindReplaceState) ReplaceEdit() *ui.TextEdit {
	return st.ensureReplaceEdit()
}

// ActiveEdit returns the currently focused field's TextEdit.
// Returns the find edit if no field is explicitly focused or if
// the replace field is hidden (ReplaceMode == false).
func (st *FindReplaceState) ActiveEdit() *ui.TextEdit {
	if st == nil {
		return nil
	}
	if st.FocusedField == 1 && st.ReplaceMode {
		return st.ensureReplaceEdit()
	}
	return st.ensureFindEdit()
}

// Find is the search that the window describes.
func (st *FindReplaceState) Find() ui.FindQuery {
	return ui.FindQuery{Text: st.Query(), Replace: st.Replace(), CaseSensitive: st.CaseSensitive, WholeWord: st.WholeWord, Regex: st.Regex}
}

// SetFind fills the window with a search.
func (st *FindReplaceState) SetFind(q ui.FindQuery) {
	st.SetQuery(q.Text)
	st.SetReplace(q.Replace)
	st.SetOptions(q.CaseSensitive, q.WholeWord, q.Regex)
}
