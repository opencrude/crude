package viewmodel

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi/kitty"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/core/coreclient"
	"crude/internal/providersim"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
)

// Submit through the actual connected composer and core, then preview from a
// newly attached viewer. This covers canonical admission, wire projection and
// hydration rather than seeding the new attachment fields in a UI fixture.
func TestConnectedPostedAttachmentsSurviveViewerReattach(t *testing.T) {
	var calls atomic.Int32
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn {
		calls.Add(1)
		return simulatedAnswer("connected attachments accepted")
	})
	provider.SetModelCap("test-model", true, true)
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat), func(ws *workspace.Workspace) {
		app := ws.AppDefaults()
		app.UI.AttachmentOpen = setting.AttachmentOpenCrude
		ws.SetAppDefaults(app)
	})
	root := t.TempDir()
	first := newRemoteJourneyShell(t, runtime, root)
	agentID := remoteJourneyCreate(t, first)
	app := first.app
	if _, ok := app.RefStore().(*coreclient.References); !ok {
		t.Fatal("journey is not using the connected reference owner")
	}
	const content = "Complete connected attachment content\n\nEXACT CONNECTED TAIL"
	text, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: content})
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	img.SetNRGBA(1, 1, color.NRGBA{B: 255, A: 255})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	media, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedImage, Mime: "image/png", Data: encoded.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	app.composer.input.SetReferenceDraft("Inspect ", nil)
	app.composer.input.InsertReference(text)
	app.composer.input.InsertText(" and ")
	app.composer.input.InsertReference(media)
	literal := "Literal example: " + text.DisplayName()
	app.composer.input.InsertText("\n" + literal)
	app.setFocusInput()
	_, command := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, command)
	remoteJourneyUntil(t, []remoteJourneyShell{first}, func() bool {
		return strings.Contains(app.View().RenderContent(), "connected attachments accepted")
	})

	second := newRemoteJourneyShell(t, runtime, root)
	secondCalls := recordDesktopLauncher(t, second.app)
	remoteJourneyUntil(t, []remoteJourneyShell{first, second}, func() bool {
		return second.app.AgentView.ActiveID() == agentID && strings.Contains(second.app.View().RenderContent(), "connected attachments accepted")
	})
	second.app.composer.input.SetInput("PEER DRAFT MUST SURVIVE PREVIEWS")
	x, y := attachmentTranscriptPoint(t, second.app, literal)
	x += len("Literal example: ")
	_, press := second.app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	_, release := second.app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, second.app, press)
	runAppCommand(t, second.app, release)
	if currentAttachmentWindow(second.app) != nil {
		t.Fatal("ordinary prose with an identical label opened after reattach")
	}
	clickTranscriptAttachment(t, second.app, text.DisplayName())
	copyEditor := second.app.EditorState.Editor
	if currentAttachmentWindow(second.app) == nil || copyEditor == nil || copyEditor.ReadOnly() || copyEditor.Value() != content ||
		copyEditor.FilePath() != "" || copyEditor.Modified() || copyEditor.DocumentState().DocumentID == "" {
		t.Fatal("captured text did not open as a clean, editable copy in its own window")
	}
	copyTab, tabs := second.app.Win.ActiveTab().ID, second.app.Win.TabCount()
	second.app.switchToAgentView(agentID)
	clickTranscriptAttachment(t, second.app, text.DisplayName())
	if second.app.Win.ActiveTab().ID != copyTab || second.app.Win.TabCount() != tabs {
		t.Fatal("opening the attachment again made a second copy")
	}
	if retained, ok := second.app.RefStore().Reference(text.ID); !ok || retained.Content != content {
		t.Fatal("reading a transfer projection replaced the canonical reference")
	}
	closeAttachmentWindowForTest(t, second.app)
	if currentAttachmentWindow(second.app) != nil || second.app.Win.TabByID(copyTab) != nil {
		t.Fatal("closing the unchanged copy kept its tab or asked to save it")
	}
	clickTranscriptAttachment(t, second.app, media.DisplayName())
	if currentAttachmentWindow(second.app) == nil || second.app.activeImageView() == nil || second.app.Win.ActiveTab().Resource.ID != attachmentWindowPath(media) {
		t.Fatal("reattached image did not open the exact native image window")
	}
	// NewApp animates popup reveal on ordinary product ticks (local stand-in
	// fixtures do not). Drive that real lifecycle, then inspect its presented
	// body rather than the initial collapsed animation frame.
	remoteJourneyUntil(t, []remoteJourneyShell{first, second}, func() bool {
		_, _ = second.app.Update(TickMsg(time.Now()))
		return strings.Contains(second.app.View().RenderContent(), "▀")
	})
	second.app.probeTerminalImages()
	second.app.Update(uv.CellSizeEvent{Width: 9, Height: 24})
	second.app.Update(uv.KittyGraphicsEvent{Options: kitty.Options{ID: int(second.app.terminals.images.probeID)}, Payload: []byte("OK")})
	if view := second.app.View(); len(view.Images) != 1 || !strings.ContainsRune(view.RenderContent(), kitty.Placeholder) || strings.ContainsRune(view.RenderContent(), '▀') {
		t.Fatal("reattached connected media did not use native terminal graphics")
	}
	closeAttachmentWindowForTest(t, second.app)

	// An edit changes only the copy; the sent attachment keeps its text.
	clickTranscriptAttachment(t, second.app, text.DisplayName())
	edited := second.app.EditorState.Editor
	_, paste := second.app.Update(tea.PasteMsg{Content: "EDITED "})
	runAppCommand(t, second.app, paste)
	if edited == nil || edited.Value() == content || !edited.Modified() {
		t.Fatal("the copy did not accept an edit")
	}
	if retained, ok := second.app.RefStore().Reference(text.ID); !ok || retained.Content != content {
		t.Fatal("editing the copy changed the sent attachment")
	}
	// Save through the regular first-save dialog before returning to chat.
	// Otherwise the still-open, dirty document window can cover the next link.
	renameConnectedKey(t, second, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if !second.app.overlayHost.IsOpen(ui.OverlayFilePicker) {
		t.Fatal("saving the copy did not ask for a destination")
	}
	remoteJourneyUntil(t, []remoteJourneyShell{second}, func() bool {
		return !second.app.FilePicker.AsyncDirectoryLoading()
	})
	renameConnectedKey(t, second, tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	const copyName = "edited-attachment.txt"
	_, paste = second.app.Update(tea.PasteMsg{Content: copyName})
	runAppCommand(t, second.app, paste)
	renameConnectedKey(t, second, tea.KeyPressMsg{Code: tea.KeyEnter})
	target := filepath.Join(root, copyName)
	remoteJourneyUntil(t, []remoteJourneyShell{second}, func() bool {
		return edited.FilePath() == target && !edited.Modified()
	})
	if saved, err := os.ReadFile(target); err != nil || string(saved) != edited.Value() || string(saved) == content {
		t.Fatalf("the copy did not save its edited content: %q (%v)", saved, err)
	}
	runAppCommand(t, second.app, second.app.closePopupWindowByID(string(paneWindowID(second.app.Win.ActiveGroup()))))
	second.app.switchToAgentView(agentID)
	if second.app.composer.input.Value() != "PEER DRAFT MUST SURVIVE PREVIEWS" || calls.Load() != 1 {
		t.Fatal("attachment preview consumed a draft or replayed model work")
	}
	reader := second.app.RefStore().(*coreclient.References)
	got, err := reader.ReadReferenceMedia(t.Context(), media)
	if err != nil || !bytes.Equal(got, encoded.Bytes()) {
		t.Fatalf("native preview changed connected image bytes: %v", err)
	}

	// A real Settings save must republish this ordinary sparse preference, then
	// the very same hydrated link opens in the OS without a restart or new turn.
	second.app.openWorkspaceSettings()
	body := second.app.settingsSurface(second.app.overlayHost.Window(ui.OverlayWorkspaceSettings))
	model := body.Model()
	for index, category := range model.Categories() {
		if category.Form != nil && category.Form.Field("attachment-open") != nil {
			model.SelectCategory(index)
			model.SetValueForTest(index, "attachment-open", setting.AttachmentOpenSystem)
		}
	}
	save := body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.save"})
	if save.Cmd == nil {
		t.Fatal("attachment preference did not prepare Save")
	}
	saveMsg, ok := save.Cmd().(settingsui.SaveMsg)
	if !ok {
		t.Fatal("attachment preference emitted no ordinary settings save")
	}
	runAppCommand(t, second.app, func() tea.Msg { return saveMsg })
	remoteJourneyUntil(t, []remoteJourneyShell{first, second}, func() bool {
		return first.app.ws.LoadAppSettings().UI.AttachmentOpen == setting.AttachmentOpenSystem && !body.Model().Saving()
	})
	second.app.overlayHost.Close(ui.OverlayWorkspaceSettings)
	second.app.switchToAgentView(agentID)
	clickTranscriptAttachment(t, second.app, media.DisplayName())
	path := desktopAttachmentFile(t, secondCalls, false)
	copy, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(copy, encoded.Bytes()) || path == media.FilePath || currentAttachmentWindow(second.app) != nil {
		t.Fatalf("connected System app destination lost original media or still opened native preview: %q %v", path, err)
	}
	third := newRemoteJourneyShell(t, runtime, root)
	thirdCalls := recordDesktopLauncher(t, third.app)
	remoteJourneyUntil(t, []remoteJourneyShell{first, second, third}, func() bool {
		// Registry selection and settings are independent of transcript
		// hydration. A human cannot click the reattached link until it paints.
		return third.app.AgentView.ActiveID() == agentID &&
			third.app.ws.LoadAppSettings().UI.AttachmentOpen == setting.AttachmentOpenSystem &&
			strings.Contains(third.app.View().RenderContent(), media.DisplayName())
	})
	clickTranscriptAttachment(t, third.app, media.DisplayName())
	desktopAttachmentFile(t, thirdCalls, false)
	if currentAttachmentWindow(third.app) != nil || calls.Load() != 1 || second.app.composer.input.Value() != "PEER DRAFT MUST SURVIVE PREVIEWS" {
		t.Fatal("saved OS destination did not survive reattach or replayed inference/consumed draft")
	}

	// History media belongs to the global immutable snapshot, not to this new
	// session's reference namespace. Import/open only the selected image.
	remoteJourneyCreate(t, third)
	third.app.composer.input.SetInput("NEW SESSION DRAFT")
	runAppCommand(t, third.app, third.app.loadRemotePromptHistory())
	key := ""
	for _, entry := range third.app.composer.history.Entries() {
		for index, selected := range entry.Attachments {
			if selected.Reference.ID == media.ID {
				key = entry.ID + ":" + strconv.Itoa(index)
				if len(entry.Attachments) != 2 || !strings.HasSuffix(entry.Text, literal) {
					t.Fatalf("history changed either the authored chips or literal prose: %+v", entry)
				}
			}
		}
	}
	if key == "" {
		t.Fatal("connected history did not retain the submitted image")
	}
	third.app.renderPromptHistory()
	runAppCommand(t, third.app, third.app.openHistoricalAttachment(key))
	path = desktopAttachmentFile(t, thirdCalls, false)
	copy, err = os.ReadFile(path)
	imported := third.app.RefStore().ListReferences()
	if err != nil || !bytes.Equal(copy, encoded.Bytes()) || len(imported) != 1 || imported[0].ID == media.ID || third.app.composer.input.Value() != "NEW SESSION DRAFT" || calls.Load() != 1 || third.app.overlayHost.IsOpen(ui.OverlayPromptHistory) {
		t.Fatalf("connected history did not open just the exact immutable image without changing the draft: refs=%+v err=%v", imported, err)
	}
	for _, entry := range third.app.composer.history.Entries() {
		if !strings.HasPrefix(key, entry.ID+":") {
			continue
		}
		cmd := third.app.recallPrompt(third.app.composer.input.RecallPrompt(entry))
		runAppCommand(t, third.app, cmd)
		if draft, spans := third.app.composer.input.Value(), third.app.composer.input.ReferenceTargets(); !strings.HasSuffix(draft, literal) ||
			len(spans) != 2 || spans[0].Start != len("Inspect ") || spans[0].ReferenceID == text.ID {
			t.Fatalf("recall did not bind only the imported occurrences: %q %+v", draft, spans)
		}
	}
}

// Both storage forms open on the core as ordinary editable documents. Saving
// changes what this same chip will send, not a client-side snapshot or draft.
func TestConnectedComposerPastesOpenAndSaveAsDocuments(t *testing.T) {
	for _, kind := range []sessiondb.Kind{sessiondb.KindPastedText, sessiondb.KindPastedTextFile} {
		t.Run(string(kind), func(t *testing.T) {
			r := remoteJourneyRuntime(t, "http://unused.invalid", func(w *workspace.Workspace) {
				cfg := w.AppDefaults()
				cfg.UI.AttachmentOpen = setting.AttachmentOpenCrude
				cfg.LSP.Enabled = false
				w.SetAppDefaults(cfg)
			})
			shell := newRemoteJourneyShell(t, r, t.TempDir())
			remoteJourneyCreate(t, shell)
			app := shell.app
			store := app.RefStore()
			ref, err := store.CreateReference(sessiondb.CreateRequest{Kind: kind, Content: "original\r\n😀tail", Inline: kind == sessiondb.KindPastedText})
			if err != nil {
				t.Fatal(err)
			}
			draft := "review " + ref.Label
			app.composer.input.SetInput(draft)
			runAppCommand(t, app, app.openAttachment(ref.ID, false))
			ed := app.EditorState.Editor
			current, _ := store.Reference(ref.ID)
			if ed == nil || !ed.IsOpen() || ed.ReadOnly() || ed.FilePath() != current.FilePath || ed.DocumentState().DocumentID == "" || ed.Value() != "original\r\n😀tail" || app.overlayHost.IsOpen(ui.OverlayTextOverlay) {
				t.Fatal("paste did not open as a shared document", current.FilePath)
			}
			renameConnectedKey(t, shell, tea.KeyPressMsg{Code: '!', Text: "!"})
			renameConnectedKey(t, shell, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
			remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return !ed.Modified() && ed.DocumentState().PendingEdits == 0 })
			got, _, err := store.ReadReferenceContent(ref.ID)
			if err != nil || got != "!original\r\n😀tail" || app.composer.input.Value() != draft {
				t.Fatalf("saved attachment=%q, draft=%q err=%v", got, app.composer.input.Value(), err)
			}
		})
	}
}
