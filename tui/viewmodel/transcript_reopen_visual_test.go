package viewmodel

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/internal/providersim"
	"crude/types/statuscenter"
)

// TestTranscriptReopenNativeVisualAcceptance paints the same saved session in
// two different core processes. The capture driver sends the real input.
func TestTranscriptReopenNativeVisualAcceptance(t *testing.T) {
	dir := os.Getenv("CRUDE_TRANSCRIPT_VISUAL_DIR")
	if dir == "" {
		t.Skip("drive with the dedicated tuishot terminal")
	}
	evidence := os.Getenv("CRUDE_CAPTURE_EVIDENCE")
	phase := os.Getenv("CRUDE_TRANSCRIPT_VISUAL_PHASE")
	if !filepath.IsAbs(dir) || !filepath.IsAbs(evidence) || phase != "live" && phase != "reopen" {
		t.Fatal("set absolute fixture and evidence paths and select live or reopen")
	}
	home, root := filepath.Join(dir, "home"), filepath.Join(dir, "project")
	if phase == "live" {
		for _, path := range []string{home, root} {
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var requests atomic.Int32
	server := transcriptProvider(t, &requests)
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	shell := newRemoteJourneyShell(t, runtime, root)
	var id string
	if phase == "live" {
		id = remoteJourneyCreate(t, shell)
	} else {
		session, err := os.ReadFile(filepath.Join(dir, "session"))
		if err != nil {
			t.Fatal(err)
		}
		runAppCommand(t, shell.app, shell.app.launcherResumeSession(string(session), nil))
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
			return shell.app.AgentView.ActiveID() != ""
		})
		id = shell.app.AgentView.ActiveID()
	}

	file, err := os.OpenFile(evidence, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	markers, written := make(chan string, 4), make(chan error, 1)
	go func() {
		var err error
		for marker := range markers {
			if err == nil {
				_, err = file.WriteString(marker + "\n")
			}
		}
		written <- errors.Join(err, file.Close())
	}()
	shell.app.onboarding.trust.askedOwner = shell.app.ws
	shell.app.onboarding.trust.askedGen = shell.app.workspaces.switchGen.Load()
	shell.app.setFocusInput()
	model := &transcriptVisual{captureShell: captureShell{App: shell.app}, id: id, live: phase == "live", markers: markers}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	model.App.SetProgram(program)
	_, runErr := program.Run()
	model.App.SetProgram(nil)
	model.App.StopAsyncIO()
	close(markers)
	if err := errors.Join(runErr, <-written, model.App.CloseWorkspaceAttachment(), runtime.Close()); err != nil {
		t.Fatal(err)
	}
	if !model.ordered {
		t.Fatalf("no frame showed the ordered transcript: %s", model.observed)
	}
	if model.live {
		if !model.waiting || requests.Load() != 2 {
			t.Fatalf("live fixture did not show a reply during the wait and settle: requests=%d", requests.Load())
		}
		if err := os.WriteFile(filepath.Join(dir, "session"), []byte(model.App.ActiveSession.SessionID), 0600); err != nil {
			t.Fatal(err)
		}
	} else if requests.Load() != 0 {
		t.Fatalf("reopened chat replayed %d requests", requests.Load())
	}
}

type transcriptVisual struct {
	captureShell
	id, observed     string
	live             bool
	ready, typed     bool
	waiting, ordered bool
	markers          chan<- string
}

func (v *transcriptVisual) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := message.(tea.KeyPressMsg); ok && key.Code == tea.KeyF12 {
		return v, tea.Quit
	}
	_, cmd := v.App.Update(message)
	return v, cmd
}

func (v *transcriptVisual) View() tea.View {
	frame := v.App.View()
	if v.ordered {
		return frame
	}
	v.observed = transcriptFrame(frame)
	if v.live && !v.ready && v.App.ActiveSession != nil && v.App.composer.hydratedFor == v.App.ActiveSession &&
		!v.App.composer.draftOwner(v.App.ActiveSession).loading && v.App.focusTarget() == FocusInput && v.App.width > 0 && v.App.height > 0 {
		v.ready = true
		v.markers <- "composer-ready"
	}
	if v.ready && !v.typed && v.App.composer.input.Value() == orderingPrompt {
		v.typed = true
		v.markers <- "first-prompt-typed"
	}
	if v.live && !v.waiting && liveReplyWaiting(v.App, v.id) && strings.Contains(v.observed, orderingReply) {
		v.waiting = true
		v.markers <- "reply-before-note"
	}
	if (!v.live || v.App.ws.AgentActivity(v.id).Status.Phase == statuscenter.AgentCompleted) &&
		transcriptOrder(v.observed, []string{orderingPrompt, orderingReply, orderingNote, orderingAnswer}) == nil {
		v.ordered = true
		v.markers <- "transcript-in-order"
	}
	return frame
}
