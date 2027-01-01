package viewmodel

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/screens/details"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace/terminalruntime"
)

// Only one subject can occupy the panel. A background terminal or a dock
// gaining focus never substitutes its data for the selected tab's.
type detailsOther struct {
	terminal string
	review   *gitReviewView
	local    *localDiffView
	saved    *detailsPick
}

func (m *App) currentDetailsOther() detailsOther {
	if p := m.details.pick; p != nil && (p.saved != "" || p.foreign != nil) {
		return detailsOther{saved: p}
	}
	tab := m.detailsTab()
	if tab != nil {
		switch tab.Resource.Kind {
		case window.ResourcePanel:
			if id, ok := terminalIDFromPanel(tab.Resource.ID); ok {
				return detailsOther{terminal: id}
			}
		case window.ResourceGitReview:
			return detailsOther{review: m.git.reviews[tab.ID]}
		case window.ResourceLocalDiff:
			return detailsOther{local: m.comparison.localDiffs[tab.ID]}
		}
	}
	return detailsOther{}
}

func (m *App) otherDetails(now time.Time) details.Data {
	other := m.details.other
	if other.saved != nil {
		return m.savedDetails(other.saved, now)
	}
	if other.terminal != "" {
		info, ok := m.terminalInfo(other.terminal)
		if !ok {
			return details.Data{Subject: "terminal:" + other.terminal, Title: "Terminal"}
		}
		return terminalDetails(info, now, m.details.nerd, clientPathWithinRoot(m.ws.RootPath(), info.CWD))
	}
	return m.reviewDetails(now)
}

func terminalDetails(info terminalruntime.Info, now time.Time, nerd, folder bool) details.Data {
	data := details.Data{Subject: "terminal:" + info.ID, Title: info.DisplayName(), Subtitle: "Terminal"}
	if nerd {
		data.Icon = ui.TerminalIcon.Nerd
	}
	if !info.Alive && !info.EndedAt.IsZero() {
		data.Subtitle = info.EndedAt.Local().Format("Ended at 15:04")
	} else if info.Alive {
		data.Subtitle = "Running"
		if !info.StartedAt.IsZero() {
			elapsed := now.Sub(info.StartedAt)
			if elapsed >= time.Minute {
				data.Subtitle = fmt.Sprintf("Running for %d min", int(elapsed.Minutes()))
			} else {
				data.Subtitle = "Running for " + rendering.FormatDuration(max(elapsed, time.Second))
			}
		}
	}
	var rows detailRows
	if info.CWD != "" {
		rows = append(rows, details.Row{ID: "cwd", Label: "Folder", Value: info.CWD, Path: true})
	}
	rows.add("program", mapBool(info.Shell, "Shell", "Command"), agentLine(info.Command), false)
	if info.PID > 0 {
		rows.add("pid", "Process ID", strconv.Itoa(info.PID), false)
	}
	rows.add("started", "Started", detailTime(info.StartedAt, now), false)
	if !info.Alive && !info.EndedAt.IsZero() {
		rows.add("ended", "Ended", fmt.Sprintf("%s, exit %d", detailTime(info.EndedAt, now), info.ExitCode), false)
	}
	if info.Cols > 0 && info.Rows > 0 {
		rows.add("grid", "Size", fmt.Sprintf("%d × %d", info.Cols, info.Rows), false)
	}
	rows.group(&data, "")
	if folder && info.CWD != "" {
		rows = append(rows, details.Row{ID: "folder", Label: "Open the folder in Files", Action: true})
		rows.group(&data, "")
	}
	return data
}

func (m *App) otherDetailAction(id string) tea.Cmd {
	other := m.details.other
	switch {
	case other.saved != nil:
		if id == "parent" {
			m.detailsDestination()
			return m.openPreviousAgent(other.saved.saved)
		}
	case other.terminal != "":
		if info, ok := m.terminalInfo(other.terminal); ok && id == "folder" && info.CWD != "" && clientPathWithinRoot(m.ws.RootPath(), info.CWD) {
			m.detailsDestination()
			return m.detailsFolder(info.CWD)
		}
	case other.review != nil || other.local != nil:
		m.openReviewDetail(strings.TrimPrefix(id, "review:"))
	}
	return nil
}
