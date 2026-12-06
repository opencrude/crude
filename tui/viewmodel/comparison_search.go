package viewmodel

import (
	tea "charm.land/bubbletea/v2"
	"crude/tui/screens/diffview"
)

type comparisonSearchSurface interface {
	SearchCommand() tea.Cmd
	SearchDone() <-chan struct{}
	StopSearch()
	WaitSearch()
}

func (m *App) visitComparisonSearch(visit func(comparisonSearchSurface)) {
	if m.git.panel != nil {
		for _, doc := range m.git.panel.ComparisonDocuments() {
			visit(doc)
		}
	}
	for _, view := range m.git.reviews {
		visit(view.screen.Document())
	}
	for _, view := range m.comparison.localDiffs {
		visit(view.screen.ComparisonReader())
	}
}

func (m *App) drainComparisonSearch() tea.Cmd {
	for done := range m.comparison.searchJobs {
		select {
		case <-done:
			delete(m.comparison.searchJobs, done)
		default:
		}
	}
	var commands []tea.Cmd
	m.visitComparisonSearch(func(s comparisonSearchSurface) {
		if command := s.SearchCommand(); command != nil {
			commands = append(commands, command)
		}
		if done := s.SearchDone(); done != nil {
			if m.comparison.searchJobs == nil {
				m.comparison.searchJobs = make(map[<-chan struct{}]comparisonSearchSurface)
			}
			m.comparison.searchJobs[done] = s
		}
	})
	return tea.Batch(commands...)
}

func (m *App) applyComparisonSearch(msg diffview.SearchReadyMsg) {
	if !msg.Apply() {
		return
	}
	m.forceFrame()
}

func (m *App) cancelComparisonSearch() {
	m.visitComparisonSearch(func(s comparisonSearchSurface) { s.StopSearch() })
}
func (m *App) stopComparisonSearch() {
	m.visitComparisonSearch(func(s comparisonSearchSurface) {
		if done := s.SearchDone(); done != nil {
			if m.comparison.searchJobs == nil {
				m.comparison.searchJobs = make(map[<-chan struct{}]comparisonSearchSurface)
			}
			m.comparison.searchJobs[done] = s
		}
	})
	m.cancelComparisonSearch()
	for _, s := range m.comparison.searchJobs {
		s.WaitSearch()
	}
	for done := range m.comparison.searchJobs {
		<-done
	}
	m.comparison.searchJobs = nil
}
