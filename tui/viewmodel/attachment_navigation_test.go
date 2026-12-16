package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/prompthistory"
	"crude/agent/sessiondb"
	"crude/tui/screens/markdownview"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/attachment"
	"crude/types/conversation"
	"crude/types/setting"
)

func TestAttachmentNavigationAcrossPaneLayouts(t *testing.T) {
	for _, tc := range []struct {
		name        string
		destination string
		surface     string
		markdown    markdownview.Mode
	}{
		{name: "same group hidden tab", destination: "same"},
		{name: "Open in editor from the attachment menu", destination: "same", surface: "menu"},
		{name: "multiple views prefer the initiating pane", destination: "duplicate"},
		{name: "source already visible beside chat"},
		{name: "left pane hidden tab", destination: "left"},
		{name: "bottom pane inside nested splits", destination: "bottom"},
		{name: "closed source opens in origin", destination: "closed"},
		{name: "hidden tab in a floating window", destination: "floating"},
		{name: "from a floating chat into docked Markdown", destination: "dock", markdown: markdownview.Preview},
		{name: "history keeps side-by-side Markdown", destination: "bottom", surface: "history", markdown: markdownview.Split},
		{name: "recalled Markdown opens once from a floating chat", destination: "closed float", surface: "recall", markdown: markdownview.Preview},
		{name: "sent reference uses the same source location", destination: "bottom", surface: "sent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := "source.txt"
			if tc.markdown != "" {
				name = "source.md"
			}
			app := askCrudeApp(t, 170, 45, map[string]string{
				name:        strings.Repeat("Paragraph.\n", 70) + "\t界 exact target\n",
				"decoy.txt": "Different document.\n",
				"spare.txt": "Document in a different window.\n",
			})
			files := openEditorTabs(t, app, name, "decoy.txt", "spare.txt")
			source := app.Win.TabByTitle(app.editorTabTitle(files[0])).ID
			decoy := app.Win.TabByTitle(app.editorTabTitle(files[1])).ID
			spare := app.Win.TabByTitle(app.editorTabTitle(files[2])).ID
			selectAttachmentTestTab(app, source)
			if tc.markdown != "" {
				app.setMarkdownMode(markdownview.Source)
			}
			ed := app.EditorState.Editor
			ed.SetCursorPosition(70, ed.TabWidth()+2) // after a tab and one wide rune
			pressAskCrude(t, app)
			chat := askChat(t, app).ID
			ref := askComposerRef(t, app)
			if ref.SourceLine != 71 || ref.SourceColumn != 3 {
				t.Fatalf("Ask did not capture the source coordinates: %+v", ref)
			}
			sourceGroup, chatGroup := app.Win.GroupOf(source), app.Win.GroupOf(chat)
			if tc.markdown != "" {
				selectAttachmentTestTab(app, source)
				app.setMarkdownMode(tc.markdown)
			}
			switch tc.destination {
			case "same":
				app.Win.MoveTabToGroup(source, chatGroup, 0)
			case "duplicate":
				view := app.showDocument(files[0], chatGroup, false)
				if view == nil || view.Tab == source {
					t.Fatal("fixture did not create an independent view")
				}
				source = view.Tab
			case "left":
				app.Win.SplitGroup(sourceGroup, ui.Vertical, false)
				selectAttachmentTestTab(app, source)
				// The click must not reload over this tab's private edit.
				ed.SetCursorPosition(0, 0)
				_, cmd := app.Update(tea.PasteMsg{Content: "unsaved "})
				runAppCommand(t, app, cmd)
				selectAttachmentTestTab(app, decoy)
			case "bottom":
				bottom := app.Win.SplitGroup(sourceGroup, ui.Vertical, false)
				upper := app.Win.SplitGroup(sourceGroup, ui.Horizontal, false)
				app.Win.MoveTabToGroup(spare, upper, 0)
				app.Win.MoveTabToGroup(source, bottom, 0)
				app.Win.MoveTabToGroup(decoy, bottom, 0)
				selectAttachmentTestTab(app, decoy)
			case "floating":
				app.openTabInWindow(source)
				app.Win.MoveTabToGroup(decoy, app.Win.GroupOf(source), 0)
				selectAttachmentTestTab(app, decoy)
				app.openTabInWindow(spare)
				app.openTabInWindow(chat)
			case "dock":
				app.openTabInWindow(spare)
				app.openTabInWindow(chat)
			case "closed", "closed float":
				runAppCommand(t, app, app.closeMainTab(app.Win.IndexOf(source), false))
				if app.Win.IndexOf(source) >= 0 {
					t.Fatal("fixture did not close the source")
				}
				source = 0
				if tc.destination == "closed float" {
					app.openTabInWindow(spare)
					app.openTabInWindow(chat)
				}
			}
			selectAttachmentTestTab(app, chat)
			if tc.destination == "floating" {
				app.Update(tea.WindowSizeMsg{Width: 78, Height: 25})
				app.View()
				for _, id := range []window.TabID{source, spare, chat} {
					fw := app.overlayHost.Window(paneWindowID(app.Win.GroupOf(id)))
					x, y := fw.Position()
					w, h := fw.Size()
					if x < 0 || y < 0 || x+w > 78 || y+h > 25 {
						t.Fatalf("floating window did not fit the resized grid: %s (%d,%d) %dx%d", fw.ID, x, y, w, h)
					}
				}
				// A user can still drag a window partly off-screen. A reference
				// must reveal its target, not place the caret outside the grid.
				fw := app.overlayHost.Window(paneWindowID(app.Win.GroupOf(source)))
				fw.SetPosition(12, 12)
			}
			origin := app.Win.ActiveGroup()
			wantGroup := origin
			if source != 0 {
				wantGroup = app.Win.GroupOf(source)
			}
			before := app.Win.TabCount()
			history := prompthistory.New()
			if tc.surface == "history" || tc.surface == "recall" {
				draft := strings.TrimSpace(app.composer.input.Value())
				history.RecordForSession(app.ws.RootPath(), app.ActiveSession.SessionID, draft, time.Now(),
					prompthistory.Attachment{Start: 0, End: len([]rune(ref.DisplayName())), Reference: ref})
				historyPath := filepath.Join(t.TempDir(), "history.json")
				if err := history.Save(historyPath); err != nil {
					t.Fatal(err)
				}
				var err error
				history, err = prompthistory.LoadFile(historyPath)
				if err != nil {
					t.Fatal(err)
				}
				app.SetPromptHistory(history)
			}
			if tc.surface == "recall" {
				runAppCommand(t, app, app.recallPrompt(app.composer.input.RecallPrompt(history.Entries()[0])))
			}
			draft := app.composer.input.Value()
			switch tc.surface {
			case "menu":
				ranges := app.composer.input.RefRanges()
				if len(ranges) != 1 {
					t.Fatal("wanted one reference for the menu")
				}
				activateMenuItem(t, menuItem(t, app.buildAttachmentContextMenu(ranges[0]), "Open in").Submenu, "Open in editor")
			case "history":
				app.renderPromptHistory()
				runAppCommand(t, app, app.openHistoricalAttachment(history.Entries()[0].ID+":0"))
			case "sent":
				label := ref.DisplayName()
				app.appendActiveMessage(conversation.ChatMessage{InternalID: "sent-source", Role: conversation.RoleUser, Content: label,
					Attachments: []attachment.Target{{ReferenceID: ref.ID, Label: label, Start: 0, End: len([]rune(label))}}})
				clickTranscriptAttachment(t, app, label)
			default:
				clickAttachmentTestChip(t, app)
			}
			painted := ansi.Strip(app.View().RenderContent())
			tab := app.Win.ActiveTab()
			if tab == nil || app.Win.ActiveGroup() != wantGroup || tab.Resource.ID != files[0] {
				t.Fatalf("landed on %+v in group %d, want %s in %d", tab, app.Win.ActiveGroup(), files[0], wantGroup)
			}
			wantCount := before
			if source == 0 {
				wantCount++
			} else if tab.ID != source {
				t.Fatal("opened a different tab instead of reusing the source view")
			}
			if app.Win.TabCount() != wantCount || app.overlayHost.IsOpen(ui.OverlayTextOverlay) {
				t.Fatal("attachment opened an extra tab or a composer overlay")
			}
			if app.Win.IsFloating(wantGroup) {
				if app.focusedPaneWindow() != wantGroup {
					t.Fatal("the target window did not take focus")
				}
			} else if app.focusedPaneWindow() != 0 {
				t.Fatal("a floating window kept focus over the docked editor")
			}
			line, column := app.EditorState.Editor.LSPCursorPosition()
			// The live Markdown view shows the caret; the hidden source editor
			// does not scroll.
			live := tc.markdown == markdownview.Preview
			if line != 70 || column != 2 || (!live && app.EditorState.Editor.ScrollY() == 0) || app.focusTarget() != FocusEditor {
				t.Fatalf("wrong editor landing: %d:%d scroll %d focus %v", line, column, app.EditorState.Editor.ScrollY(), app.focusTarget())
			}
			if !strings.Contains(painted, "exact target") {
				t.Fatal("the target line is not visible in the painted viewport")
			}
			if tc.destination == "left" && (!app.EditorState.Editor.Modified() || !strings.HasPrefix(app.EditorState.Editor.Value(), "unsaved ")) {
				t.Fatal("opening the reference discarded the existing unsaved edit")
			}
			if md := app.activeMarkdown(); tc.markdown != "" {
				wantMode := tc.markdown
				if md == nil || md.Mode() != wantMode {
					t.Fatalf("source caret not exposed in Markdown mode %v", wantMode)
				}
			}
			selectAttachmentTestTab(app, chat)
			if got := app.composer.input.Value(); got != draft {
				t.Fatalf("attachment navigation changed the agent draft: %q, want %q", got, draft)
			}
		})
	}
}

func TestAttachmentCannotCreateMissingSourceOrTakeFocusAfterSwitch(t *testing.T) {
	for _, missing := range []bool{false, true} {
		app := askCrudeApp(t, 150, 40, map[string]string{"source.txt": "Here is the source.\n", "other.txt": "Keep focus here.\n"})
		paths := openEditorTabs(t, app, "other.txt", "source.txt")
		source, other := app.Win.TabByTitle(app.editorTabTitle(paths[1])).ID, app.Win.TabByTitle(app.editorTabTitle(paths[0])).ID
		pressAskCrude(t, app)
		chat := askChat(t, app).ID
		ref := askComposerRef(t, app)
		runAppCommand(t, app, app.closeMainTab(app.Win.IndexOf(source), false))
		selectAttachmentTestTab(app, chat)
		if missing {
			if err := os.Remove(paths[1]); err != nil {
				t.Fatal(err)
			}
		}
		cmd := app.openAttachment(ref.ID, false)
		if cmd == nil {
			t.Fatal("expected asynchronous source open")
		}
		wantTab := chat
		if !missing {
			wantTab = other
			selectAttachmentTestTab(app, other)
		}
		runAppCommand(t, app, cmd)
		if app.Win.ActiveTab().ID != wantTab || app.Win.TabByTitle(app.editorTabTitle(paths[1])) != nil {
			t.Fatal("a missing or stale attachment stole focus or created a tab")
		}
		if missing {
			if _, err := os.Stat(paths[1]); !os.IsNotExist(err) {
				t.Fatalf("attachment created or changed the missing source: %v", err)
			}
		}
	}
}

func selectAttachmentTestTab(app *App, id window.TabID) {
	app.Win.SwitchTo(app.Win.IndexOf(id))
	app.focusMainGroup(app.Win.GroupOf(id))
	app.syncPaneWindowFocus()
	app.View()
}

func clickAttachmentTestChip(t *testing.T, app *App) {
	t.Helper()
	app.forceFrame()
	app.View()
	group := app.ensureMainPanes().groups[app.Win.ActiveGroup()]
	if group == nil || group.input.Empty() {
		t.Fatal("composer not mounted in the initiating pane")
	}
	chips := app.composer.input.ReferenceChips(group.input.W)
	if len(chips) != 1 {
		t.Fatalf("wanted one chip, got %+v", chips)
	}
	x, y := group.input.X+chips[0].Body.X, group.input.Y+chips[0].Body.Y
	_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
}

func TestNamedAttachmentInCrudeUsesItsDocumentView(t *testing.T) {
	app := askCrudeApp(t, 160, 40, map[string]string{"notes.md": "# Heading\n\nA note.\n"})
	setAttachmentDestination(t, app, setting.AttachmentOpenCrude)
	paths := openEditorTabs(t, app, "notes.md")
	editorTab := app.Win.TabByTitle(app.editorTabTitle(paths[0])).ID
	app.setMarkdownMode(markdownview.Source)
	pressAskCrude(t, app)
	chat := askChat(t, app).ID
	selectAttachmentTestTab(app, editorTab)
	app.setMarkdownMode(markdownview.Preview)
	app.openTabInWindow(editorTab)
	selectAttachmentTestTab(app, chat)
	app.composer.input.SetInput("Read this file")
	target := app.sessionDraft()
	runAppCommand(t, app, app.attachFiles(target, paths))
	ref := askComposerRef(t, app)
	if ref.Kind != sessiondb.KindSelectedFile || ref.SourcePath == "" {
		t.Fatalf("named file did not retain an editor destination: %+v", ref)
	}
	before := app.Win.TabCount()
	clickAttachmentTestChip(t, app)
	app.View()
	if app.Win.ActiveTab().ID != editorTab || app.focusedPaneWindow() != app.Win.GroupOf(editorTab) || app.Win.TabCount() != before ||
		app.activeMarkdown() == nil || app.activeMarkdown().Mode() != markdownview.Preview {
		t.Fatal("file-only reference did not reuse the existing Markdown preview")
	}

	imagePath := filepath.Join(app.ws.RootPath(), "example.png")
	if err := os.WriteFile(imagePath, attachmentImageBytes(t), 0o600); err != nil {
		t.Fatal(err)
	}
	runAppCommand(t, app, app.openFileInWindow(imagePath))
	app.View()
	image := app.Win.ActiveTab()
	if !isImageTab(image) || !app.Win.IsFloating(image.Group) {
		t.Fatal("fixture did not open the image in its own window")
	}
	imageID := image.ID
	selectAttachmentTestTab(app, chat)
	app.composer.input.SetInput("Look at this image")
	runAppCommand(t, app, app.attachFiles(app.sessionDraft(), []string{imagePath}))
	before = app.Win.TabCount()
	clickAttachmentTestChip(t, app)
	if app.Win.ActiveTab().ID != imageID || app.focusedPaneWindow() != app.Win.GroupOf(imageID) || app.Win.TabCount() != before {
		t.Fatal("named image did not reuse its integrated image view")
	}
}
