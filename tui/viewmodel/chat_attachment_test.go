package viewmodel

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/prompthistory"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/attachment"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/workspace"
)

func newTranscriptAttachmentApp(t *testing.T) *App {
	t.Helper()
	app := newFullTestApp(t)
	setAttachmentDestination(t, app, setting.AttachmentOpenCrude)
	wsOf(app).Logger = stubLogger{}
	app.width, app.height = 120, 36
	app.AddOrchestrator("attachment-owner")
	app.ActiveSession = workspace.NewSession("attachment-owner", t.TempDir(), nil, stubLogger{})
	app.maybeHydrateComposerDraft()
	app.composer.input.SetInput("KEEP MY COMPOSER DRAFT")
	return app
}

func currentAttachmentWindow(app *App) *wm.FloatingWindow {
	tab := app.Win.ActiveTab()
	if tab == nil || !isAttachmentWindowPath(tab.Resource.ID) {
		return nil
	}
	return app.overlayHost.Window(paneWindowID(tab.Group))
}

func closeAttachmentWindowForTest(t *testing.T, app *App) {
	t.Helper()
	fw := currentAttachmentWindow(app)
	if fw == nil {
		t.Fatal("no attachment in a normal pane window")
	}
	runAppCommand(t, app, app.closePopupWindowByID(fw.ID))
}

func clickTranscriptAttachment(t *testing.T, app *App, label string) {
	t.Helper()
	x, y := attachmentTranscriptPoint(t, app, label)
	_, press := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	_, release := app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, app, press)
	runAppCommand(t, app, release)
}

func retainedAttachmentRows(t *testing.T, ref sessiondb.Reference, text string) []conversation.Message {
	t.Helper()
	dir := t.TempDir()
	db := sessiondb.OpenAndMigrateAt(dir)
	if err := sessiondb.CreateSessionRow(db, "attachment-owner"); err != nil {
		t.Fatal(err)
	}
	input := provider.NewTextMessage("user", text)
	input.InternalID = "historical-input"
	input.Origin = provider.OriginHuman
	meta := sessiondb.DisplayMeta{SnapshotVersion: sessiondb.ConversationSnapshotVersion, DisplayContent: text, ReferenceLabels: []string{ref.DisplayName()}, Snapshots: []conversation.Message{{InternalID: input.InternalID, Role: conversation.RoleUser, Origin: provider.OriginHuman, Content: text, ReferenceLabels: []string{ref.DisplayName()}}}}
	if err := sessiondb.AppendMessageWithMeta(db, "attachment-owner", input, 1, meta); err != nil {
		t.Fatal(err)
	}
	selection := provider.NewMultiPartMessage("user", []provider.ContentPart{{Type: "text", Text: ref.AgentText()}})
	selection.InternalID = input.InternalID + "-references"
	selection.Origin, selection.Visibility = provider.OriginRuntimeContext, provider.VisibilityContextOnly
	if err := sessiondb.AppendMessageWithMeta(db, "attachment-owner", selection, 1, sessiondb.DisplayMeta{ContextOnly: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = sessiondb.OpenAndMigrateAt(dir)
	defer db.Close()
	rows, err := sessiondb.LoadMessagesWithMeta(db)
	if err != nil {
		t.Fatal(err)
	}
	return workspace.ConvertMessagesForDisplay(rows)
}

func TestHistoricalAttachmentSQLiteReopenRenderedClickUsesRetainedID(t *testing.T) {
	for _, width := range []int{54, 120} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			app := newTranscriptAttachmentApp(t)
			app.width = width
			ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "EXACT HISTORICAL CONTENT"})
			if err != nil {
				t.Fatal(err)
			}
			// Reuse the original label for unrelated current content. A label lookup
			// would open the wrong attachment; the retained header names the old ID.
			if _, ok := app.RefStore().RenameReference(ref.ID, "[renamed historical attachment]"); !ok {
				t.Fatal("rename failed")
			}
			if _, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Label: ref.Label, Content: "WRONG LABEL-COLLISION CONTENT"}); err != nil {
				t.Fatal(err)
			}
			views := retainedAttachmentRows(t, ref, "Inspect "+ref.Label)
			if len(views) != 1 || len(views[0].Attachments) != 1 || views[0].Attachments[0].ReferenceID != ref.ID {
				t.Fatalf("lost retained source identity: %+v", views)
			}
			app.hydrateActiveMessages(ChatMessagesFromViews(views))
			clickTranscriptAttachment(t, app, ref.Label)
			if ed := app.EditorState.Editor; currentAttachmentWindow(app) == nil || ed == nil || !ed.ReadOnly() || ed.Value() != ref.Content {
				t.Fatal("history did not open the exact read-only document in a pane window")
			}
			_, _ = app.Update(tea.PasteMsg{Content: "MUTATION"})
			if app.EditorState.Editor.Value() != ref.Content {
				t.Fatal("history preview mutated")
			}
			closeAttachmentWindowForTest(t, app)
			if app.composer.input.Value() != "KEEP MY COMPOSER DRAFT" {
				t.Fatal("preview changed composer")
			}
		})
	}
}

func TestPostedAttachmentDragLiteralForeignAndStaleOwners(t *testing.T) {
	for _, scenario := range []string{"drag-back", "shift-selection", "literal", "foreign", "closed", "workspace", "session", "pane"} {
		t.Run(scenario, func(t *testing.T) {
			app := newTranscriptAttachmentApp(t)
			ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "PRIVATE CONTENT"})
			if err != nil {
				t.Fatal(err)
			}
			text := "Inspect " + ref.Label
			targets := attachment.Locate(text, []attachment.Target{{ReferenceID: ref.ID, Label: ref.Label}})
			if scenario == "literal" {
				targets = nil
			}
			if scenario == "foreign" {
				ref.SessionID = "foreign-session"
				app.RefStore().AddExisting(ref)
			}
			app.appendActiveMessage(conversation.ChatMessage{InternalID: "negative", Role: conversation.RoleUser, Content: text, Attachments: targets})
			x, y := attachmentTranscriptPoint(t, app, ref.Label)
			mod := tea.KeyMod(0)
			if scenario == "shift-selection" {
				mod = tea.ModShift
			}
			_, _ = app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: mod})
			if scenario == "drag-back" {
				_, _ = app.Update(tea.MouseMotionMsg{X: x + 4, Y: y, Button: tea.MouseLeft})
				_, _ = app.Update(tea.MouseMotionMsg{X: x, Y: y, Button: tea.MouseLeft})
			}
			_, command := app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
			if scenario == "drag-back" || scenario == "shift-selection" || scenario == "literal" {
				runAppCommand(t, app, command)
				if currentAttachmentWindow(app) != nil {
					t.Fatal("selection or literal prose opened attachment")
				}
				return
			}
			if scenario == "foreign" {
				runAppCommand(t, app, command)
				if currentAttachmentWindow(app) != nil || app.overlayHost.IsOpen(ui.OverlayTextOverlay) {
					t.Fatal("foreign reference leaked")
				}
				return
			}
			switch scenario {
			case "closed":
				app.composer.cancelAttachmentOpen()
			case "workspace":
				app.workspaces.switchGen.Add(1)
			case "session":
				app.ActiveSession = workspace.NewSession("new-session", t.TempDir(), nil, stubLogger{})
			case "pane":
				app.AddOrchestrator("other-pane")
				app.switchToAgentView("other-pane")
			}
			runAppCommand(t, app, command)
			if currentAttachmentWindow(app) != nil {
				t.Fatal("stale result populated changed owner")
			}
		})
	}
}

func TestHistoricalImageRenderedClickUsesNativePixels(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	img := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	for y := range 2 {
		for x := range 4 {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(40 + x*50), G: uint8(y * 240), B: 120, A: 255})
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedImage, Mime: "image/png", Data: data.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	views := retainedAttachmentRows(t, ref, "Inspect "+ref.Label)
	app.hydrateActiveMessages(ChatMessagesFromViews(views))
	clickTranscriptAttachment(t, app, ref.Label)
	if currentAttachmentWindow(app) == nil || app.activeImageView() == nil || !strings.Contains(app.View().RenderContent(), "▀") {
		t.Fatal("historical image opened no actual native pixels")
	}
}

func TestPostedFileBackedPastedTextIsReadOnlyNativeContent(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	path := t.TempDir() + "/retained.txt"
	content := strings.Repeat("Full original text retained without truncation\n", 2000) + "EXACT END"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedTextFile, FilePath: path})
	if err != nil {
		t.Fatal(err)
	}
	app.appendActiveMessage(conversation.ChatMessage{InternalID: "file-post", Role: conversation.RoleUser, Content: ref.Label, Attachments: []attachment.Target{{Start: 0, End: len([]rune(ref.Label)), ReferenceID: ref.ID, Label: ref.Label}}})
	clickTranscriptAttachment(t, app, ref.Label)
	if ed := app.EditorState.Editor; currentAttachmentWindow(app) == nil || ed == nil || !ed.ReadOnly() || ed.Value() != content {
		t.Fatal("file-backed sent text opened externally, truncated or editable")
	}
}

func TestPostedImageNativePreviewPreservesActualBytes(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.NRGBA{R: 255, A: 255})
	img.Set(1, 0, color.NRGBA{G: 255, A: 255})
	img.Set(0, 1, color.NRGBA{B: 255, A: 255})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedImage, Mime: "image/png", Data: encoded.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	app.appendActiveMessage(conversation.ChatMessage{InternalID: "image-post", Role: conversation.RoleUser, Content: ref.Label, Attachments: []attachment.Target{{Start: 0, End: len([]rune(ref.Label)), ReferenceID: ref.ID, Label: ref.Label}}})
	clickTranscriptAttachment(t, app, ref.Label)
	if currentAttachmentWindow(app) == nil || app.activeImageView() == nil || app.Win.ActiveTab().Resource.ID != attachmentWindowPath(ref) {
		t.Fatal("image did not open native image body")
	}
	if !strings.Contains(app.View().RenderContent(), "▀") {
		t.Fatal("native preview never painted image pixels")
	}
	raw, err := os.ReadFile(ref.FilePath)
	if err != nil || !bytes.Equal(raw, encoded.Bytes()) {
		t.Fatal("preview changed captured image bytes")
	}
}

func TestPromptHistoryInlineAttachmentUsesSameReadOnlyViewer(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	chat := app.Win.ActiveTab().ID
	app.SetPromptHistory(prompthistory.New())
	ref := sessiondb.Reference{ID: "actual-old-id", SessionID: "old-session", Kind: sessiondb.KindPastedText, Label: "[Pasted Text1]", Content: "history snapshot content"}
	app.composer.history.Record(ref.Label, time.Now(), prompthistory.Attachment{Start: 0, End: len(ref.Label), Reference: ref})
	entry := app.composer.history.Entries()[0]
	app.renderPromptHistory()
	command := app.openHistoricalAttachment(entry.ID + ":0")
	runAppCommand(t, app, command)
	if ed := app.EditorState.Editor; currentAttachmentWindow(app) == nil || ed == nil || !ed.ReadOnly() || ed.Value() != ref.Content {
		t.Fatal("inline history did not use a read-only editor window")
	}
	if app.overlayHost.IsOpen(ui.OverlayPromptHistory) {
		t.Fatal("history modal shields native preview")
	}
	windowTab, count := app.Win.ActiveTab().ID, app.Win.TabCount()
	app.Win.SwitchTo(app.Win.IndexOf(chat))
	app.focusMainGroup(app.Win.GroupOf(chat))
	app.View()
	app.renderPromptHistory()
	runAppCommand(t, app, app.openHistoricalAttachment(entry.ID+":0"))
	if app.Win.ActiveTab().ID != windowTab || app.Win.TabCount() != count {
		t.Fatal("opening the same saved attachment created a second window")
	}
}

func attachmentTranscriptPoint(t *testing.T, app *App, label string) (int, int) {
	t.Helper()
	app.paintShellFrame()
	buf := app.mainSurf.Buffer()
	for y := app.chat.rect.Y; y < app.chat.rect.Y+app.chat.rect.H; y++ {
		var line strings.Builder
		for x := app.chat.rect.X; x < app.chat.rect.X+app.chat.rect.W; x++ {
			ch := buf.Get(x, y).Char
			if ch == 0 {
				ch = ' '
			}
			line.WriteRune(ch)
		}
		if at := strings.Index(line.String(), label); at >= 0 {
			return app.chat.rect.X + at + 1, y
		}
	}
	t.Fatalf("attachment %q not painted in transcript %+v", label, app.chat.rect)
	return 0, 0
}

func TestPostedAttachmentRenderedClickOpensNativePreview(t *testing.T) {
	app := newFullTestApp(t)
	setAttachmentDestination(t, app, setting.AttachmentOpenCrude)
	wsOf(app).Logger = stubLogger{}
	app.width, app.height = 120, 36
	app.AddOrchestrator("attachment-owner")
	app.ActiveSession = workspace.NewSession("attachment-owner", t.TempDir(), nil, stubLogger{})
	app.maybeHydrateComposerDraft()
	ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "retained attachment content"})
	if err != nil {
		t.Fatal(err)
	}
	state := app.ws.AgentMgr().Node("attachment-owner").State
	state.Messages.AppendMessage(conversation.Message{InternalID: "posted-attachment", Role: conversation.RoleUser,
		Content: "Inspect " + ref.DisplayName(), ReferenceLabels: []string{ref.DisplayName()}, Attachments: attachment.Locate("Inspect "+ref.DisplayName(), []attachment.Target{{ReferenceID: ref.ID, Label: ref.DisplayName()}})})
	app.syncAgentMessages("attachment-owner", false)
	x, y := attachmentTranscriptPoint(t, app, ref.DisplayName())
	_, press := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	if currentAttachmentWindow(app) != nil {
		t.Fatal("transcript preview opened before release")
	}
	_, release := app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, app, press)
	runAppCommand(t, app, release)
	if currentAttachmentWindow(app) == nil {
		t.Fatal("rendered posted attachment click did not open the native reference viewer")
	}
	if ed := app.EditorState.Editor; ed == nil || !ed.ReadOnly() || ed.Value() != ref.Content {
		t.Fatal("posted attachment is not an immutable complete preview")
	}
}
