package dataupdate

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/core/coreprotocol"
)

// A short update can finish before the first frame. The shell must not wait
// for a second final event before continuing into the session picker.
func TestUpdateAlreadyFinishedWhenPageOpens(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	m := NewModel(ctx, coreprotocol.DataUpdate{Phase: coreprotocol.DataUpdateFinished, Final: true, Files: 1, FilesDone: 1}, nil, nil)
	if !strings.Contains(m.View().RenderContent(), "100%") {
		t.Fatal("final frame did not show 100%")
	}
	_, err := tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutRenderer()).Run()
	if err != nil || m.Result() != Continue {
		t.Fatalf("finished page: result=%v err=%v", m.Result(), err)
	}
}

func TestUpdateConnectionLossOffersContinueWithoutClaimingTheUpdateStopped(t *testing.T) {
	m := NewModel(t.Context(), coreprotocol.DataUpdate{
		Phase: coreprotocol.DataUpdateUpdating, Files: 8, FilesDone: 3, Done: 31, Total: 100,
	}, nil, nil)
	m.Update(tea.WindowSizeMsg{Width: 62, Height: 20})
	m.Update(statusMsg(Status{Err: errors.New("private transport detail")}))
	frame := strings.Join(strings.Fields(ansi.Strip(m.View().RenderContent())), " ")
	for _, want := range []string{"Could not read the update status", "Select Continue to connect again.", "Last report: 3 of 8 files updated."} {
		if !strings.Contains(frame, want) {
			t.Fatalf("missing %q: %s", want, frame)
		}
	}
	for _, forbidden := range []string{"update stopped", "private transport detail", "31%"} {
		if strings.Contains(frame, forbidden) {
			t.Fatalf("showed %q as current information: %s", forbidden, frame)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.Result() != Continue {
		t.Fatal("the default action did not let the shell connect again")
	}
}

func TestUpdatePathsWrapWithoutLosingTheirEnd(t *testing.T) {
	path := "C:/Users/" + strings.Repeat("long-directory/", 8) + "backup-3621304585"
	for _, size := range []tea.WindowSizeMsg{{Width: 158, Height: 39}, {Width: 66, Height: 23}} {
		m := NewModel(t.Context(), coreprotocol.DataUpdate{Phase: coreprotocol.DataUpdateUpdating, Backup: path, Files: 228, FilesDone: 165, Done: 52, Total: 100}, nil, nil)
		m.Update(size)
		view := ansi.Strip(m.View().RenderContent())
		for _, want := range []string{"52%", "165 of 228 files complete", "Backup folder", "3621304585"} {
			if !strings.Contains(view, want) {
				t.Fatalf("%+v missing %q: %s", size, want, view)
			}
		}
	}
}

func TestBlockedUpdateExplainsRecovery(t *testing.T) {
	for _, size := range []tea.WindowSizeMsg{{Width: 140, Height: 38}, {Width: 54, Height: 18}} {
		for _, backup := range []string{"", "/profile/backups/update-4321"} {
			status := coreprotocol.DataUpdate{Phase: coreprotocol.DataUpdateBlocked, Final: true, Problems: []coreprotocol.DataUpdateProblem{{Path: "workspaces/ws/workspace.db", Detail: "database is malformed"}}, Backup: backup}
			m := NewModel(t.Context(), status, nil, nil)
			m.Update(size)
			view := strings.Join(strings.Fields(ansi.Strip(m.View().RenderContent())), " ")
			for _, want := range []string{"workspace.db", "Keep", "backup", "separate profile", backup} {
				if !strings.Contains(view, want) {
					t.Fatalf("%+v missing %q in %s", size, want, view)
				}
			}
		}
	}
}
