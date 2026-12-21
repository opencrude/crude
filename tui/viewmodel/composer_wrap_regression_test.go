package viewmodel

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
)

func TestComposerCaretAfterFillingWrappedRow(t *testing.T) {
	for _, width := range []int{80, 160} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			app := newFullTestApp(t)
			wsOf(app).Logger = stubLogger{}
			app.width, app.height = width, 40
			app.AddOrchestrator("owner")
			app.maybeHydrateComposerDraft()
			app.paintShellFrame()
			pad := app.Theme.Spacing.PadLR
			textWidth := app.composer.input.InputTextWidth()
			original := "A long draft " + strings.Repeat("x", textWidth-1)
			app.composer.input.SetInput(original)
			app.composer.input.SetCursorFlat(len(original))
			app.paintShellFrame()

			_, _ = app.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
			app.paintShellFrame()
			if app.composer.input.Value() != original+"x" || app.composer.input.CursorFlat() != len(original)+1 {
				t.Fatal("filling the row changed draft text or the insertion boundary")
			}
			b := app.composer.rect
			caret := app.mainSurf.Buffer().Get(b.X+pad, b.Y+3)
			if b.H < 4 || caret.Char != ' ' || !caret.Attr.Has(cell.AttrReverse) {
				t.Fatalf("the filled row has no visible end caret: bounds=%+v candidate=%+v", b, caret)
			}
		})
	}
}

func TestComposerTypingSpaceInWrappedGapKeepsDraftAndPaintedCursor(t *testing.T) {
	for _, width := range []int{80, 160} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			app := newFullTestApp(t)
			wsOf(app).Logger = stubLogger{}
			app.width, app.height = width, 40
			app.AddOrchestrator("owner")
			app.maybeHydrateComposerDraft()
			app.paintShellFrame()
			pad := app.Theme.Spacing.PadLR
			textWidth := app.composer.input.InputTextWidth()
			original := strings.Repeat("a", textWidth) + " x"
			app.composer.input.SetInput(original)
			app.composer.input.SetCursorFlat(textWidth)
			app.paintShellFrame()

			// The user's exact path: App.Update -> dispatchChatKey ->
			// input.Model.Update -> TextArea.Update -> EnsureCursorVisible.
			_, _ = app.Update(tea.KeyPressMsg{Code: ' ', Text: " "})
			app.paintShellFrame()
			if app.composer.input.Value() != strings.Repeat("a", textWidth)+"  x" || app.composer.input.CursorFlat() != textWidth+1 {
				t.Fatalf("typing changed the draft/cursor: %q at %d", app.composer.input.Value(), app.composer.input.CursorFlat())
			}
			cursor := app.mainSurf.Buffer().Get(app.composer.rect.X+pad, app.composer.rect.Y+2)
			if cursor.Char != 'x' || !cursor.Attr.Has(cell.AttrReverse) {
				t.Fatalf("wrapped gap lost its visible reverse-block cursor: %+v", cursor)
			}
			_, _ = app.Update(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
			app.paintShellFrame()
			if app.composer.input.Value() != original || app.composer.input.CursorFlat() != textWidth {
				t.Fatalf("typing fix broke composer undo: %q at %d", app.composer.input.Value(), app.composer.input.CursorFlat())
			}
		})
	}
}
