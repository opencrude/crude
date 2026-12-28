package viewmodel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/workspace/promptrefs"

	tea "charm.land/bubbletea/v2"

	"crude/agent/prompthistory"
	"crude/agent/sessiondb"
	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/types/attachment"
	"crude/types/conversation"
	"crude/workspace"
)

func setAttachmentDestination(t *testing.T, app *App, destination string) {
	t.Helper()
	settings := app.ws.AppDefaults()
	settings.UI.AttachmentOpen = destination
	wsOf(app).SetAppDefaults(settings)
}

func attachmentImageBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 8, 4))
	for y := range 4 {
		for x := range 8 {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 30), G: uint8(y * 60), A: 255})
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func desktopAttachmentFile(t *testing.T, calls <-chan desktopLaunchRecord, reveal bool) string {
	t.Helper()
	return requireDesktopLaunch(t, calls, reveal)
}

func TestPastedAttachmentChipAndPreviewUseTheSameName(t *testing.T) {
	for _, kind := range []sessiondb.Kind{sessiondb.KindPastedText, sessiondb.KindPastedTextFile, sessiondb.KindPastedImage} {
		t.Run(string(kind), func(t *testing.T) {
			app := newTranscriptAttachmentApp(t)
			setAttachmentDestination(t, app, "crude")
			request := sessiondb.CreateRequest{Kind: kind, Title: "Clipboard capture description", Mime: "text/plain", Content: "original", Inline: kind == sessiondb.KindPastedText}
			if kind == sessiondb.KindPastedImage {
				request.Mime, request.Content, request.Data = "image/png", "", attachmentImageBytes(t)
			}
			ref, err := app.RefStore().CreateReference(request)
			if err != nil {
				t.Fatal(err)
			}
			draft := "Keep this draft " + ref.Label
			app.composer.input.SetInput(draft)
			app.paintShellFrame()
			chips := app.composer.input.ReferenceChips(app.composer.rect.W)
			if len(chips) != 1 || chips[0].ID != ref.ID {
				t.Fatalf("missing clipboard chip: %+v", chips)
			}
			x, y := app.composer.rect.X+chips[0].Body.X+1, app.composer.rect.Y+chips[0].Body.Y
			_, command := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
			runAppCommand(t, app, command)
			window := currentAttachmentWindow(app)
			if kind == sessiondb.KindPastedImage {
				if window == nil || window.Content.(*ui.WindowFrameWidget).Frame().Title() != chips[0].Label {
					t.Fatal("image preview lost its label")
				}
			} else {
				ed := app.EditorState.Editor
				if window != nil || ed == nil || !ed.IsOpen() || ed.ReadOnly() || ed.BaseTitle() != chips[0].Label || ed.Value() != "original" {
					t.Fatal("pasted text did not open in a named editor tab")
				}
				current, _ := app.RefStore().Reference(ref.ID)
				if current.FilePath != ed.FilePath() || current.ID != ref.ID {
					t.Fatal("editor did not open the attached file")
				}
			}
			if app.composer.input.Value() != draft {
				t.Fatal("preview changed the composer draft")
			}
		})
	}
}

func TestAttachmentDestinationAllEntryPoints(t *testing.T) {
	for _, destination := range []string{"", "system", "file-manager", "crude"} {
		for _, entry := range []string{"chip", "action", "posted", "sqlite", "prompt-history"} {
			t.Run(destination+"/"+entry, func(t *testing.T) {
				app := newTranscriptAttachmentApp(t)
				calls := recordDesktopLauncher(t, app)
				setAttachmentDestination(t, app, destination)
				original := attachmentImageBytes(t)
				ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedImage, Mime: "image/png", Data: original})
				if err != nil {
					t.Fatal(err)
				}
				switch entry {
				case "chip":
					app.composer.input.SetInput("KEEP MY COMPOSER DRAFT " + ref.Label)
					app.paintShellFrame()
					chips := app.composer.input.ReferenceChips(app.composer.rect.W)
					if len(chips) != 1 {
						t.Fatal("image chip is absent")
					}
					x, y := app.composer.rect.X+chips[0].Body.X+1, app.composer.rect.Y+chips[0].Body.Y
					_, command := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
					runAppCommand(t, app, command)
				case "action":
					// The chip's open action, as menus and semantic control send it.
					runAppCommand(t, app, app.handleHostAction(&ui.Action{ID: "input.attachment.open", Payload: ref.ID}))
				case "posted", "sqlite":
					if entry == "sqlite" {
						app.hydrateActiveMessages(ChatMessagesFromViews(retainedAttachmentRows(t, ref, "Inspect "+ref.Label)))
					} else {
						app.appendActiveMessage(conversation.ChatMessage{InternalID: "posted", Role: conversation.RoleUser, Content: ref.Label, Attachments: attachment.Locate(ref.Label, []attachment.Target{{ReferenceID: ref.ID, Label: ref.Label}})})
					}
					clickTranscriptAttachment(t, app, ref.Label)
				case "prompt-history":
					app.SetPromptHistory(prompthistory.New())
					app.composer.history.Record(ref.Label, time.Now(), prompthistory.Attachment{Start: 0, End: len(ref.Label), Reference: ref})
					app.renderPromptHistory()
					runAppCommand(t, app, app.openHistoricalAttachment(app.composer.history.Entries()[0].ID+":0"))
				}
				if destination == "crude" || destination == "" {
					if currentAttachmentWindow(app) == nil || !strings.Contains(app.View().RenderContent(), "▀") {
						t.Fatal("Crude preference did not open native image preview")
					}
				} else {
					if currentAttachmentWindow(app) != nil || strings.Contains(app.View().RenderContent(), "▀") {
						t.Fatal("OS destination still opened the blocky preview")
					}
					path := desktopAttachmentFile(t, calls, destination == "file-manager")
					data, err := os.ReadFile(path)
					if err != nil || !bytes.Equal(data, original) || filepath.Ext(path) != ".png" || path == ref.FilePath {
						t.Fatalf("OS app did not receive the full original image as a private .png copy: %q %v", path, err)
					}
					if err := os.WriteFile(path, []byte("edited externally"), 0o600); err != nil {
						t.Fatal(err)
					}
					app.StopAsyncIO()
					if _, err := os.Stat(path); !os.IsNotExist(err) {
						t.Fatal("shell shutdown retained the external attachment copy")
					}
				}
				data, err := os.ReadFile(ref.FilePath)
				if err != nil || !bytes.Equal(data, original) || !strings.HasPrefix(app.composer.input.Value(), "KEEP MY COMPOSER DRAFT") {
					t.Fatal("opening changed the canonical image bytes or consumed the draft")
				}
			})
		}
	}
}

func TestSystemAttachmentTextAndSelectedFile(t *testing.T) {
	for _, kind := range []sessiondb.Kind{sessiondb.KindPastedText, sessiondb.KindPastedTextFile, sessiondb.KindSelectedFile} {
		t.Run(string(kind), func(t *testing.T) {
			app := newTranscriptAttachmentApp(t)
			calls := recordDesktopLauncher(t, app)
			setAttachmentDestination(t, app, "system")
			const content = "EXACT complete attachment\nEnd of full original text"
			req := sessiondb.CreateRequest{Kind: kind, Content: content}
			if kind == sessiondb.KindSelectedFile {
				req.FilePath = filepath.Join(t.TempDir(), "selected & untrusted.txt")
				if err := os.WriteFile(req.FilePath, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ref, err := app.RefStore().CreateReference(req)
			if err != nil {
				t.Fatal(err)
			}
			command := app.openAttachment(ref.ID, false)
			requireNoDesktopLaunch(t, calls)
			if currentAttachmentWindow(app) != nil {
				t.Fatal("opening began an in-app viewer on Update")
			}
			runAppCommand(t, app, command)
			path := desktopAttachmentFile(t, calls, false)
			data, err := os.ReadFile(path)
			if err != nil || string(data) != content || filepath.Ext(path) != ".txt" {
				t.Fatalf("text launch lost source content or file association: %q %q %v", path, data, err)
			}
			if (path == ref.FilePath) != (kind == sessiondb.KindSelectedFile) {
				t.Fatal("selected local source/captured copy ownership is wrong")
			}
		})
	}
}

// Without a choice, a click opens the attachment in Crude. A file that Crude
// cannot show gets an error with the next step: the click starts no other app.
func TestAttachmentOpensInCrudeByDefault(t *testing.T) {
	for name, content := range map[string]string{
		"notes.txt":   "plain text",
		"report.docx": "PK\x03\x04\x00\x00\x00\xff\xfe\x00binary",
		"tool.exe":    "MZ\x00\x00\x00\xff\xfe\x00binary",
	} {
		t.Run(name, func(t *testing.T) {
			app := newTranscriptAttachmentApp(t)
			setAttachmentDestination(t, app, "")
			calls := recordDesktopLauncher(t, app)
			path := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindSelectedFile, FilePath: path, SourcePath: path})
			if err != nil {
				t.Fatal(err)
			}
			runAppCommand(t, app, app.openAttachment(ref.ID, false))
			requireNoDesktopLaunch(t, calls)
			tab := app.Win.ActiveTab()
			opened := tab != nil && filepath.Base(tab.Resource.ID) == name
			if shown := name == "notes.txt"; opened != shown {
				t.Fatalf("opened in Crude = %v, want %v: %+v", opened, shown, tab)
			} else if shown {
				return
			}
			if screen := rendering.StripAnsi(app.View().RenderContent()); !strings.Contains(screen, "Could not open the file") {
				t.Fatalf("the failed open is silent:\n%s", screen)
			}
		})
	}
}

type foreignAttachmentMedia struct {
	promptrefs.SessionStore
	data []byte
	read func(context.Context) error
}

func (s *foreignAttachmentMedia) ReadReferenceMedia(ctx context.Context, expected sessiondb.Reference) ([]byte, error) {
	if expected.FilePath != `C:\foreign-only\CON.png` {
		return nil, fmt.Errorf("wrong reference requested")
	}
	if s.read != nil {
		if err := s.read(ctx); err != nil {
			return nil, err
		}
	}
	return s.data, nil
}

func TestForeignAttachmentUsesOriginalMediaNeverLocalPath(t *testing.T) {
	app := newTranscriptAttachmentApp(t)
	calls := recordDesktopLauncher(t, app)
	setAttachmentDestination(t, app, "system")
	ref := sessiondb.Reference{ID: "exact-remote-image", SessionID: app.ActiveSession.SessionID, Kind: sessiondb.KindPastedImage, Mime: "image/png", FilePath: `C:\foreign-only\CON.png`}
	store := &foreignAttachmentMedia{SessionStore: app.RefStore(), data: attachmentImageBytes(t)}
	store.AddExisting(ref)
	app.ActiveSession.RefStore = store
	app.ws = &desktopFilesPort{Workspace: app.ws}
	runAppCommand(t, app, app.openAttachment(ref.ID, false))
	path := desktopAttachmentFile(t, calls, false)
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, store.data) || strings.Contains(path, "foreign-only") || filepath.Base(path) != "preview-CON.png" {
		t.Fatalf("foreign image was not transferred by exact reference: %q %v", path, err)
	}
}

func TestAttachmentPreparationRejectsStaleOwnersAndReference(t *testing.T) {
	for _, boundary := range []string{"workspace", "session", "pane", "reference", "replace", "shutdown"} {
		t.Run(boundary, func(t *testing.T) {
			app := newTranscriptAttachmentApp(t)
			calls := recordDesktopLauncher(t, app)
			setAttachmentDestination(t, app, "system")
			ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "must not launch"})
			if err != nil {
				t.Fatal(err)
			}
			command := app.openAttachment(ref.ID, false)
			prepared := command().(attachmentPreparedMsg)
			switch boundary {
			case "workspace":
				app.beginWorkspaceSwitch()
			case "session":
				app.ActiveSession = workspace.NewSession("other", t.TempDir(), nil, stubLogger{})
			case "pane":
				app.AddOrchestrator("other-pane")
				app.switchToAgentView("other-pane")
			case "reference":
				if err := app.RefStore().DeleteReference(ref.ID); err != nil {
					t.Fatal(err)
				}
			case "replace":
				app.openAttachmentIn(ref.ID, "crude")
			case "shutdown":
				app.StopAsyncIO()
			}
			runAppCommand(t, app, app.applyAttachmentPrepared(prepared))
			requireNoDesktopLaunch(t, calls)
		})
	}
}

func TestAttachmentRunningDownloadIsCancelledBeforeDesktopLaunch(t *testing.T) {
	for _, boundary := range []string{"switch", "replace", "shutdown"} {
		t.Run(boundary, func(t *testing.T) {
			app := newTranscriptAttachmentApp(t)
			calls := recordDesktopLauncher(t, app)
			setAttachmentDestination(t, app, "system")
			started := make(chan struct{})
			store := &foreignAttachmentMedia{SessionStore: app.RefStore(), read: func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				return ctx.Err()
			}}
			ref := sessiondb.Reference{ID: "blocked", SessionID: app.ActiveSession.SessionID, Kind: sessiondb.KindPastedImage, FilePath: `C:\foreign-only\CON.png`}
			store.AddExisting(ref)
			app.ActiveSession.RefStore = store
			cmd := app.openAttachment(ref.ID, false)
			done := make(chan tea.Msg, 1)
			go func() { done <- cmd() }()
			<-started
			switch boundary {
			case "switch":
				app.beginWorkspaceSwitch()
			case "replace":
				app.openAttachment(ref.ID, false)
			case "shutdown":
				app.StopAsyncIO()
			}
			select {
			case result := <-done:
				msg := result.(attachmentPreparedMsg)
				if !errors.Is(msg.err, context.Canceled) {
					t.Fatalf("download survived owner: %v", msg.err)
				}
				runAppCommand(t, app, app.applyAttachmentPrepared(msg))
			case <-time.After(2 * time.Second):
				t.Fatal("owned download did not finish after cancellation")
			}
			requireNoDesktopLaunch(t, calls)
		})
	}
}

func TestAttachmentContextMenuDestinationsIgnorePreference(t *testing.T) {
	for _, action := range []string{"Open with default app", "Show in file manager", "Preview in Crude"} {
		t.Run(action, func(t *testing.T) {
			app := newTranscriptAttachmentApp(t)
			calls := recordDesktopLauncher(t, app)
			setAttachmentDestination(t, app, "crude")
			ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedImage, Mime: "image/png", Data: attachmentImageBytes(t)})
			if err != nil {
				t.Fatal(err)
			}
			app.composer.input.SetInput(ref.Label)
			menu := app.buildAttachmentContextMenu(app.composer.input.RefRanges()[0])
			messages := make(chan tea.Msg, 2)
			restore := installDetachedMessageSinkForTest(app, func(msg tea.Msg) { messages <- msg })
			defer restore()
			activateMenuItem(t, menuItem(t, menu, "Open in").Submenu, action)
			select {
			case msg := <-messages:
				_, command := app.Update(msg)
				runAppCommand(t, app, command)
			case <-time.After(2 * time.Second):
				t.Fatal("explicit menu action did not complete")
			}
			if action == "Preview in Crude" {
				requireNoDesktopLaunch(t, calls)
				if currentAttachmentWindow(app) == nil || !strings.Contains(app.View().RenderContent(), "▀") {
					t.Fatal("explicit native preview unavailable")
				}
			} else {
				path := desktopAttachmentFile(t, calls, action == "Show in file manager")
				if _, err := os.Stat(path); err != nil || currentAttachmentWindow(app) != nil {
					t.Fatal("explicit OS action followed the Crude preference")
				}
			}
		})
	}
}

func TestAttachmentLaunchRechecksCancellationAndReference(t *testing.T) {
	for _, boundary := range []string{"reference", "switch", "replace"} {
		t.Run(boundary, func(t *testing.T) {
			app := newTranscriptAttachmentApp(t)
			calls := recordDesktopLauncher(t, app)
			setAttachmentDestination(t, app, "system")
			ref, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "never launch"})
			if err != nil {
				t.Fatal(err)
			}
			prepared := app.openAttachment(ref.ID, false)().(attachmentPreparedMsg)
			launch := app.applyAttachmentPrepared(prepared)
			switch boundary {
			case "reference":
				if err := app.RefStore().DeleteReference(ref.ID); err != nil {
					t.Fatal(err)
				}
			case "switch":
				app.beginWorkspaceSwitch()
			case "replace":
				app.openAttachmentIn(ref.ID, "crude")
			}
			runAppCommand(t, app, launch)
			requireNoDesktopLaunch(t, calls)
		})
	}
}
