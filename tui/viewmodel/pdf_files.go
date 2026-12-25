package viewmodel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/insight/catalog"
	"crude/internal/clientstate"
	"crude/tui/pdfdoc"
	"crude/tui/screens/pdfview"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/setting"
	"crude/workspace/fileio"
)

// A PDF file opens in a read-only "pdf:" tab, the way a 3D model opens in a
// "model:" tab: the same open routes, pane and window movement, close and
// remembered panes. A pdfview.Screen shows the document. It opens the file
// itself, on its own goroutine, through the opener this file gives it: a
// core's file ranges for a remote project, so a large PDF is read only
// where the view needs it, or the local file. A change that the project
// watcher reports reopens the file in the same view, which keeps its page
// and zoom (see model_reload.go).

const pdfTabPrefix = "pdf:"

func pdfTabTitle(path string) string { return pdfTabPrefix + path }

func isPDFTab(tab *window.Tab) bool {
	return tab != nil && tab.Resource.Kind == window.ResourceDocument &&
		strings.HasPrefix(tab.Title, pdfTabPrefix)
}

// pdfFilePath reports whether the catalog opens path as a PDF document.
func pdfFilePath(path string) bool {
	return catalog.Current().PreviewForPath(path) == catalog.PreviewPDF
}

func (p *panesFeature) pdfView(id window.TabID) *pdfview.Screen {
	if p.layout == nil {
		return nil
	}
	if view := p.layout.views[id]; view != nil {
		return view.pdf
	}
	return nil
}

// activePDFView returns the screen of the focused PDF tab.
func (m *App) activePDFView() *pdfview.Screen {
	if m.Win == nil || !isPDFTab(m.Win.ActiveTab()) {
		return nil
	}
	return m.panes.pdfView(m.Win.ActiveTab().ID)
}

// pdfOpener returns how a PDF tab reads its file: through the core's file
// ranges for a project the core serves, or from the local file.
func (m *App) pdfOpener(path string) pdfview.Opener {
	files, remote := m.ws.(shellport.ClientFiles)
	readFiles, external := paneReadAuthority(files, remote, m.ws.RootPath(), path)
	ranges, ranged := m.ws.(shellport.LargeFiles)
	pages, drawn := m.ws.(shellport.PDFPages)
	switch {
	case remote && drawn && pdfdoc.Remote:
		return func(context.Context) (pdfdoc.Source, func(), error) {
			return pdfdoc.NewRemoteSource(func(ctx context.Context, question []byte) ([]byte, []byte, error) {
				got, err := pages.ReadPDF(ctx, coreprotocol.PDFRequest{Path: path, External: external, Question: question})
				if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok && fault.Code == coreprotocol.FaultFileChanged {
					return nil, nil, pdfdoc.ErrChanged
				}
				return got.Answer, got.Picture, err
			}), nil, nil
		}
	case remote && ranged:
		return func(ctx context.Context) (pdfdoc.Source, func(), error) {
			src, err := pdfdoc.NewRangeSource(ctx, coreRangeReader(ranges, path, external))
			return src, nil, err
		}
	case remote:
		return func(ctx context.Context) (pdfdoc.Source, func(), error) {
			data, err := readPaneImage(ctx, readFiles, path, external)
			if err != nil {
				return nil, nil, err
			}
			return bytes.NewReader(data), nil, nil
		}
	}
	return func(ctx context.Context) (pdfdoc.Source, func(), error) { return openLocalPDF(ctx, path) }
}

// coreRangeReader reads parts of a file through the core. A file that
// changed since the first read fails with pdfdoc.ErrChanged.
func coreRangeReader(files shellport.LargeFiles, path string, external bool) pdfdoc.RangeReader {
	return func(ctx context.Context, offset, limit int64, version string) ([]byte, int64, string, error) {
		limit = min(limit, coreprotocol.MaxRangeRead)
		got, err := files.ReadFileRange(ctx, coreprotocol.FileRangeRequest{Path: path, External: external,
			Offset: offset, Limit: int(limit), Version: version})
		if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok && fault.Code == coreprotocol.FaultFileChanged {
			return nil, 0, "", pdfdoc.ErrChanged
		}
		if err != nil {
			return nil, 0, "", err
		}
		return got.Data, got.Total, got.Version, nil
	}
}

// openLocalPDF wraps the same checked ranges used by model and image snapshots.
func openLocalPDF(ctx context.Context, path string) (pdfdoc.Source, func(), error) {
	read, closeFile, err := localRangeReader(path)
	if err != nil {
		return nil, nil, err
	}
	src, err := pdfdoc.NewRangeSource(ctx, read)
	if err != nil {
		closeFile()
		return nil, nil, err
	}
	return src, closeFile, nil
}

func localRangeReader(path string) (pdfdoc.RangeReader, func(), error) {
	if err := fileio.CheckDirectoryNoSymlinks(filepath.Dir(path)); err != nil {
		return nil, nil, err
	}
	before, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := fileio.OpenReadSharedDelete(path)
	if err != nil {
		return nil, nil, err
	}
	opened, err := f.Stat()
	if err == nil && !os.SameFile(before, opened) {
		err = errors.New("the file changed while it was opened")
	}
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	version, err := fileio.FileChangeVersion(path, opened)
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return func(ctx context.Context, offset, limit int64, _ string) ([]byte, int64, string, error) {
		if ctx.Err() != nil {
			return nil, 0, "", ctx.Err()
		}
		data := make([]byte, min(limit, opened.Size()-offset))
		_, readErr := f.ReadAt(data, offset)
		after, err := fileio.FileChangeVersion(path, opened)
		if err != nil || after != version {
			return nil, 0, "", pdfdoc.ErrChanged
		}
		return data, opened.Size(), version, readErr
	}, func() { _ = f.Close() }, nil
}

// newPDFScreen makes the view of a PDF tab. Its workers post results
// through the event bus; applyPDFMsg installs them on Update.
func (m *App) newPDFScreen(id window.TabID, path string) *pdfview.Screen {
	bus := m.eventBus
	screen := m.images.pictures.pdfs.NewScreen(m.Theme, ui.ComponentID(fmt.Sprintf("main-panes/pdf-%d", id)), filepath.Base(path),
		m.pdfOpener(path), func(msg tea.Msg) {
			if bus != nil {
				bus.Send(msg)
			} else if m, ok := msg.(pdfview.Msg); ok {
				m.Discard()
			}
		})
	if c := m.composer.draftClient; c != nil {
		screen.BindNotes(path, clientstate.DocumentNotes{Store: c.store, Attachment: c.attachment, Workspace: c.workspaceID}, m.runDetachedAsyncCmd)
	}
	return screen
}

// showPanePDF selects the pane's tab for path, or adds one that opens the
// file. It reports whether a tab shows the file.
func (m *App) showPanePDF(path string, group window.GroupID, activate bool) bool {
	if m.Win == nil || !m.Win.HasGroup(group) {
		return false
	}
	if tab := m.Win.GroupTabByTitle(group, pdfTabTitle(path)); tab != nil {
		if activate {
			m.Win.SwitchTo(m.Win.IndexOf(tab.ID))
			m.unfocus()
			m.handleTabSwitch()
		}
		return true
	}
	tab := m.Win.AddTab(group, window.Resource{Kind: window.ResourceDocument, ID: path}, pdfTabTitle(path), activate)
	if tab == nil {
		return false
	}
	tab.DisplayTitle = filepath.Base(path)
	p := m.ensureMainPanes()
	screen := m.newPDFScreen(tab.ID, path)
	m.configurePDFGraphics(screen)
	p.views[tab.ID] = &mainPaneView{pdf: screen}
	if activate {
		m.unfocus()
		m.handleTabSwitch()
	}
	return true
}

// releasePDFTab stops the tab's workers and closes its file.
func (m *App) releasePDFTab(id window.TabID) {
	if m.panes.layout == nil {
		return
	}
	v := m.panes.layout.views[id]
	if v == nil || v.pdf == nil {
		return
	}
	v.pdf.Close()
	delete(m.panes.layout.views, id)
}

func (m *App) closePDFTab(id window.TabID) {
	m.releasePDFTab(id)
	m.closeDocumentTab(id)
	m.handleTabSwitch()
	if m.Win.TabCount() == 0 && m.AgentView.VisibleCount() == 0 {
		m.openLauncher()
	}
	m.forceFrame()
}

// configurePDFGraphics gives the view the terminal's image protocol and
// cell size, and whether its pages keep their own colors on a dark theme.
// It reports a change.
func (m *App) configurePDFGraphics(screen *pdfview.Screen) bool {
	graphics := m.terminalGraphics()
	screen.SetSixelCopy(m.terminals.images.sixelCopy)
	original := screen.SetOriginalColors(m.editor.settings.DocumentColorsOrDefault() == setting.DocumentColorsOriginal)
	return screen.SetImageGraphics(graphics.Protocol, graphics.CellWidth, graphics.CellHeight) || original
}

// applyPDFMsg installs a worker's result on the view that asked for it, or
// moves its scroll animation one step. A result for a closed tab is dropped.
func (m *App) applyPDFMsg(msg pdfview.Msg) tea.Cmd {
	if m.panes.layout == nil {
		msg.Discard()
		return nil
	}
	for _, v := range m.panes.layout.views {
		if v.pdf == nil || !msg.For(v.pdf) {
			continue
		}
		paint, cmd := v.pdf.Apply(msg)
		if paint {
			if v.pdf.LayoutStale() {
				if host := m.hostFor(v.pdf.ID()); host != nil {
					host.MarkLayout()
				}
			}
			m.markScenePaint(v.pdf.ID())
			m.forceFrame()
		}
		return cmd
	}
	msg.Discard()
	return nil
}

// pdfReloadDueMsg reopens a PDF tab after its file changed, once no newer
// change came.
type pdfReloadDueMsg struct {
	tab        window.TabID
	screen     *pdfview.Screen
	seq        uint64
	generation uint64
}

func (m *App) startPDFReload(msg pdfReloadDueMsg) {
	if m.panes.layout == nil || m.Win == nil || msg.generation != m.workspaces.switchGen.Load() {
		return
	}
	view := m.panes.layout.views[msg.tab]
	tab := m.Win.TabByID(msg.tab)
	if view == nil || view.pdf != msg.screen || view.modelReload != msg.seq || !isPDFTab(tab) {
		return
	}
	view.pdf.Refresh(m.pdfOpener(tab.Resource.ID))
}

// schedulePDFReload waits a moment before the reopen, so that one save that
// writes several times opens the file once.
func schedulePDFReload(due pdfReloadDueMsg) tea.Cmd {
	return tea.Tick(modelReloadDelay, func(time.Time) tea.Msg { return due })
}

func (m *App) openPDFNotes(request pdfview.NotesMenu) tea.Cmd {
	s := request.Target
	if !request.Current() || m.activePDFView() != s {
		return nil
	}
	anchor, ok := m.screenRectOf(s.ID())
	if !ok {
		return nil
	}
	anchor.W, anchor.H = min(3, anchor.W), min(1, anchor.H)
	return m.openMenuFor(anchor, m.boundPDFMenu(request))
}

// pdfMenuAt is the menu of a press on the pages of a PDF that a host shows.
func (m *App) pdfMenuAt(host *ui.Host, x, y int) (*ui.ContextMenuState, bool) {
	if host == nil {
		return nil, false
	}
	id := host.HitTest(x, y)
	s, ok := host.Component(id).(*pdfview.Screen)
	if !ok || m.activePDFView() != s {
		return nil, false
	}
	r, _ := host.ScreenRect(id)
	return m.boundPDFMenu(s.PageMenu(x-r.X, y-r.Y)), true
}

// boundPDFMenu makes each command of a PDF's menu check, when it runs, that
// the same document still shows, and passes on what the command asks for.
func (m *App) boundPDFMenu(request pdfview.NotesMenu) *ui.ContextMenuState {
	s := request.Target
	if s == nil || request.Menu == nil {
		return nil
	}
	owner := m.paneOwner(m.Win.ActiveTab().ID, m.Win.ActiveGroup())
	var bind func(*ui.ContextMenuState)
	bind = func(menu *ui.ContextMenuState) {
		for _, section := range menu.Sections {
			for i := range section.Items {
				item := &section.Items[i]
				if item.Submenu != nil {
					bind(item.Submenu)
					continue
				}
				run := item.Action
				if run == nil {
					continue
				}
				item.Action = owner.action(m, func() {
					if !request.Current() || m.activePDFView() != s {
						return
					}
					run()
					if host := m.hostFor(s.ID()); host != nil {
						host.MarkLayout()
						host.Focus(s.ID())
					}
					if action := s.TakeAction(); action != nil {
						m.runDetachedAsyncCmd(m.handleHostAction(action))
					}
					m.forceFrame()
				})
			}
		}
	}
	bind(request.Menu)
	return request.Menu
}
