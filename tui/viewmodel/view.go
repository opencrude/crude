package viewmodel

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/internal/buildinfo"
	"crude/internal/elevation"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/details"
	"crude/tui/screens/launcher"
	"crude/tui/screens/panelchrome"
	"crude/tui/screens/shellchat"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/shelltree"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace/agentstate"
)

func (m *App) View() tea.View {
	if m.width == 0 || m.height == 0 {
		return m.newTerminalView("")
	}
	m.syncMemoryBrowserLifecycle()
	if m.shouldDeferFrame() {
		return m.newSurfaceTerminalView()
	}
	m.renderCtx.ViewportWidth = m.usableWidth()
	m.renderCtx.ViewportHeight = m.height
	m.renderCtx.SpinFrame = m.SpinFrame
	m.renderCtx.TerminalBlurred = m.terminals.blurred
	m.renderCtx.Touch = m.viewer.touch
	m.renderCtx.Phone = m.phoneChrome()
	m.renderCtx.CaretHidden = m.caretHidden()
	m.syncRenderFocus()
	m.configureShell()
	m.prepareShellSurface()
	m.applyPixelMotionLayout()
	// Host generations own both source ink and mounted geometry. With no
	// floating layers, a clean retained Host is already the complete frame;
	// reuse its publication rather than clearing/composing/snapshotting it.
	// Floating owners keep their ordinary independent composition path.
	ghost := m.dragGhost()
	if m.framePresented && !m.rootHost.NeedsPaint() && !m.windowManager.HasWindows() && !m.windowManager.NeedsRender() &&
		!ghost.Active() && !m.dragGhostPainted {
		m.publishAhead(time.Now()) // rows out of view can still be missing
		return m.newSurfaceTerminalView()
	}
	m.compositor.BeginFrame()
	// Fill the root with the active theme background so uncovered cells
	// (padding rows, transparent blits) follow the preset instead of the
	// terminal's default colour; otherwise light presets leave dark strips.
	if m.Theme != nil {
		bg := cell.BlankCell(rendering.ThemeColorToCell(m.Theme.Colors.Bg))
		m.compositor.Root().Buffer().Fill(bg)
	}
	// BeginFrame clears root children; re-mount the single shell surface.
	if m.mainSurf != nil {
		m.compositor.Root().AddChild(m.mainSurf)
		m.mainSurf.SetZOrder(0)
	}
	// The root tree: one Host paints the whole shell into one full-screen
	// surface. Floating windows are rendered by the WM on top afterwards.
	m.paintShellSurface()
	m.paintPaneDropPreview()
	// Preview ink is transient and drawn after Host paint. Leave its owning
	// region damaged so moving/cancelling it restores the retained content.
	if m.panes.layout != nil && m.panes.layout.drop != nil {
		m.rootHost.MarkComponentPaint(m.panes.layout.ID())
	}
	m.syncPlanHover()
	m.syncConnectionHover()
	m.positionCompletion()
	if state := m.lsp.signature; state != nil && state.shown {
		m.positionAutomaticSignatureHelp(state)
	}
	m.positionEditorPickers()
	m.positionDiagnosticPopups()
	m.positionSourcePopovers()

	m.windowManager.Render(m.compositor.Root(), m.renderCtx)
	m.roundWindows()
	m.windowManager.ClearNeedsRender()

	m.compositor.Composite()
	m.dragGhostPainted = m.paintDragGhost(ghost)
	m.captureTerminalImages()
	m.showSelectionWithoutColor()

	m.compositor.PresentSurface()
	m.noteFramePresented(time.Now())
	m.publishTouch()

	m.publishAhead(time.Now())

	return m.newSurfaceTerminalView()
}

func (m *App) newSurfaceTerminalView() tea.View {
	v := m.newTerminalView("")
	v.Surface = m.compositor.CurrentSurface()
	v.TextSizing = m.terminals.textSizing
	v.Images = m.images.placements
	v.SixelCopy = m.terminals.images.sixelCopy
	v.Written = m.touchWritten()
	return v
}

// Pair resources with the completed cell publication, not later source state.
// A coalesced View must retain the resources referenced by its retained cells
// until a newly painted frame removes/replaces both together. Every mounted
// component that paints placeholders publishes its placements: image tabs,
// and the pictures of every chat, preview and editor popover, in the shell
// and in every window.
func (m *App) captureTerminalImages() {
	clear(m.images.placements)
	placements := m.images.placements[:0]
	placements = m.rootHost.AppendImagePlacements(placements)
	placements = append(placements, m.images.frame...)
	if m.windowManager != nil {
		for _, fw := range m.windowManager.Windows() {
			placements = windowContentHost(fw).AppendImagePlacements(placements)
		}
	}
	if chat := m.images.pictures.chat; chat != nil {
		chat.markdown.FinishFrame()
	}
	// Map iteration order must not turn an unchanged set into a new terminal
	// publication. Sort by immutable resource ID; one picture shown twice is
	// one placement.
	slices.SortFunc(placements, func(a, b tea.ImagePlacement) int {
		return cmp.Compare(a.Image.ID(), b.Image.ID())
	})
	m.images.placements = slices.CompactFunc(placements, func(a, b tea.ImagePlacement) bool { return a.Image == b.Image })
}

func (m *App) newTerminalView(output string) tea.View {
	v := tea.NewView(output)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeAllMotion
	v.ReportFocus = true
	v.FileDrops = m.viewer.nativeDrops && m.viewer.hosted == nil
	v.RemoteFileDrops = v.FileDrops && m.viewer.ssh
	v.KeyboardEnhancements = ui.KeyboardEnhancements()
	v.WindowTitle = m.terminalIdentity()
	v.IconName = v.WindowTitle
	v.BackgroundColor = m.frameBackground()
	return v
}

func (m *App) terminalIdentity() string {
	workspaceName := m.workspaceName()
	workspaceName = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, workspaceName))
	product := "Crude"
	if buildinfo.UsesDevelopmentProfile() {
		product = "Crude dev"
	}
	if workspaceName == "" || workspaceName == "." || workspaceName == string(filepath.Separator) {
		return elevation.Title(product)
	}
	return elevation.Title(workspaceName + " - " + product)
}

// contentLayout is the per-frame shell geometry computed by
// computeContentLayout. It drives BOTH the shell slot rects in the root
// tree AND the viewmodel's mouse-policy regions (editor/divider/status).
type contentLayout struct {
	SidebarW       int
	ContentW       int
	InnerW         int
	PadLR          int
	ChatAreaTop    int
	ChatH          int
	InputLineCount int
	ShowMainInput  bool
	InputRect      ui.Rect
	ChatRect       ui.Rect
	EditorRect     ui.Rect
	DeckRect       ui.Rect
	TermDockRect   ui.Rect
}

// computeContentLayout computes the shell geometry for one frame. It keeps
// every side effect the legacy buildMainView produced (window width, input
// shell height, chat/editor/input/deck rects, tree position, message
// list bounds) but produces no ANSI: the root tree paints the shell.
func (m *App) computeContentLayout() contentLayout {
	bounds := m.mainPaneBounds()
	left, width := bounds.X, bounds.W
	pad, inner := ui.ContentInset(width, m.contentPad())
	dockH := m.termDockHeightClamped()
	bottom := bounds.Y + bounds.H
	p := m.ensureMainPanes()
	p.resolve(bounds)
	m.Win.SetWidth(inner)
	lay := contentLayout{SidebarW: left, ContentW: width, InnerW: inner, PadLR: pad}
	if dockH > 0 {
		lay.TermDockRect = ui.Rect{X: left, Y: bottom, W: width, H: dockH}
	}
	m.terminals.dockRect = lay.TermDockRect
	if m.Tree != nil && m.Tree.Visible && m.Tree.Model != nil {
		m.Tree.YOffset = m.shellTopRow()
	}
	// Derive focused-view geometry using the same pane layout as painting.
	p.configure()
	if g := p.groups[m.Win.ActiveGroup()]; g != nil {
		lay.ChatRect, lay.InputRect, lay.EditorRect, lay.DeckRect = g.chat, g.input, g.editor, g.deck
		lay.ChatAreaTop = g.body.Y
		lay.ChatH = g.body.H
		if !g.chat.Empty() {
			lay.ChatH = g.chat.H
		}
		lay.InputLineCount = g.input.H
		lay.ShowMainInput = !g.input.Empty()
	}
	m.chat.rect, m.composer.rect, m.editor.rect, m.sessions.deckRect = lay.ChatRect, lay.InputRect, lay.EditorRect, lay.DeckRect
	m.chat.areaHeight = lay.ChatH
	return lay
}

// configureShell updates the root-tree slots and screen projections for one
// frame. It must run after computeContentLayout so the rects are fresh.
func (m *App) configureShell() {
	// Lazy history materialization changes projected rows during configure,
	// independently of the message that caused this presentation opportunity.
	if m.panes.layout != nil && m.subPaneProjections.AnyMaterializing() {
		m.rootHost.MarkComponentPaint(m.panes.layout.ID())
	}
	m.syncPaneWindowFocus()
	m.syncEditorTabPresentation()
	m.syncPaneWindows()
	m.syncDrawer()
	m.syncFind()
	m.syncAgentRail()
	lay := m.computeContentLayout()
	m.panes.layout.configureMessages()
	frame := m.frameInsets()

	// Persistent top chrome is inset by the shell frame; frame rows/columns
	// stay background-painted. Bottom rows belong to content now.
	activityW := m.activityChromeWidth()
	header := ui.Rect{X: frame.Left, Y: frame.Top, W: m.width - frame.Left - frame.Right, H: m.headerRows()}
	footer := ui.Rect{X: frame.Left, Y: m.height - frame.Bottom - m.footerRows(), W: header.W, H: m.footerRows()}
	if m.phoneSideways() {
		// The tab bar stands at the left edge, beside the app bar.
		header.X, header.W = activityW, m.width-activityW
		footer = ui.Rect{W: activityW, H: m.height}
	}
	m.shell.setSlot(shellHeaderSlot, true, header)
	m.shell.setSlot(shellFooterSlot, true, footer)

	// Activity bar: always-on left rail below the global application header.
	sidebarH := max((m.height-m.chromeBottomRows())-m.shellTopRow(), 1)
	m.shell.setSlot(shellActivitySlot, activityW > 0 && !m.phoneSideways(), ui.Rect{
		X: frame.Left, Y: m.shellTopRow(), W: activityW, H: sidebarH,
	})

	// Shared tool sidebar, right of the activity rail.
	sidebarActive := m.sidebarHostVisible()
	sidebarW := 0
	if sidebarActive {
		sidebarW = m.sidebarPanelWidth() + 1
	}
	m.shell.setSlot(shellSidebarSlot, sidebarActive, ui.Rect{
		X: frame.Left + activityW, Y: m.shellTopRow(), W: sidebarW, H: sidebarH,
	})
	if m.activity.view != activityFiles && m.activity.list != nil {
		m.shell.SetScreen(shellSidebarSlot, m.activity.list)
	} else if m.tree.screen != nil {
		m.shell.SetScreen(shellSidebarSlot, m.tree.screen)
	}

	m.shell.SetScreen(shellMainPanesSlot, m.panes.layout)
	m.shell.setSlot(shellMainPanesSlot, !m.panes.layout.Bounds().Empty(), m.panes.layout.Bounds())
	railW := m.agentRailWidth()
	m.shell.setSlot(shellAgentRailSlot, railW > 0, ui.Rect{X: m.width - frame.Right - railW, Y: m.shellTopRow(), W: railW, H: sidebarH})
	m.shell.setSlot(shellTermDockSlot, !lay.TermDockRect.Empty(), lay.TermDockRect)
	if m.terminals.dock != nil && !lay.TermDockRect.Empty() {
		m.terminals.dock.SetFocused(m.terminals.dockFocused)
		m.terminals.dock.PrepareResize(lay.TermDockRect.Y, 8, 6)
	}

	// Screen projections/binds (paint happens once via rootHost.Paint).
	m.configureDetails()
	m.configureHeaderScreen()
	m.configureFooterScreen()
	m.configureSidebarScreen()
	m.refreshActivityList()
	m.configureLauncherScreen()
}

func (m *App) isEditorActive() bool {
	return m.EditorState.ActiveView != "" && m.EditorState.Editor != nil && m.EditorState.Editor.IsOpen()
}

func (m *App) prepareShellSurface() {
	if m.mainSurf == nil || m.rootHost == nil || m.shell == nil {
		return
	}
	if m.mainSurf.Width() != m.width || m.mainSurf.Height() != m.height {
		m.mainSurf.Resize(m.width, m.height)
	}
	m.mainSurf.SetPosition(0, 0)
	m.mainSurf.SetVisible(true)
	m.shell.ClearDirty()
	m.rootHost.SetFrame(m.SpinFrame)
	m.rootHost.SetViewportWidth(m.usableWidth())
	m.rootHost.SetPhoneScreen(m.phoneChrome())
	m.rootHost.Resize(m.width, m.height)
	m.rootHost.RefreshLayout()
	// Structural tab operations can mount a different content screen. Resolve
	// focus after that screen is registered, before the first frame paints.
	m.rootHost.Layout()
	m.followFind()
	m.syncRootFocus()
}

func (m *App) paintShellSurface() {
	if m.mainSurf == nil || m.rootHost == nil || m.shell == nil {
		return
	}
	bg := cell.BlankCell(rendering.ThemeColorToCell(m.Theme.Colors.Bg))
	m.rootHost.PaintRegions(m.mainSurf.Buffer(), bg)
	m.paintFrame(m.mainSurf.Buffer())
	m.roundBoxes(m.rootHost, m.mainSurf.Buffer(), "", 0)
}

// syncRootFocus maps the viewmodel focus policy (focusTarget / FocusStack)
// onto the root Host's single focused component. Runs every frame so paint
// (Focused states) and key dispatch agree with the FocusStack.
func (m *App) syncRootFocus() {
	if m.rootHost == nil {
		return
	}
	defer m.syncFloatingTerminalFocus()
	defer m.syncTerminalFocusReports()
	if m.focusedPopup() == nil && m.termDockOwnsKeys() && m.terminals.dock != nil {
		m.rootHost.SetFocusActive(!m.terminals.blurred)
		cur := m.rootHost.Focused()
		if m.terminals.dock.OwnsFocus(cur) {
			return
		}
		m.rootHost.Focus(m.terminals.dock.PreferredFocus())
		return
	}
	var id ui.ComponentID
	if m.focusedPopup() == nil && m.sessionDeckCapturesInput() && m.panes.layout != nil && m.Win != nil {
		if group := m.panes.layout.groups[m.Win.ActiveGroup()]; group != nil && group.view != nil && !group.deck.Empty() {
			id = group.view.deck.ID()
		}
	}
	if id == ui.RootID {
		switch m.focusTarget() {
		case FocusDetails:
			id = details.ListID
			if m.details.first && m.details.mount != nil {
				m.details.mount.screen.SelectFirst()
				m.details.first = false
			}
		case FocusTree:
			switch m.activity.view {
			case activityFiles:
				id = shelltree.TreeID
				if current := m.rootHost.Focused(); current == shelltree.TreeID || m.tree.screen.TakesFocus(current) {
					id = current
				}
			default:
				id = activitylist.ListID
				if focus := m.applyRemoteFocus(); focus != "" {
					id = focus
				} else if current := m.rootHost.Focused(); current == activitylist.ListID || m.activity.list.TakesFocus(current) || activitylist.InPage(current) ||
					(m.activity.view == activitySettings && current == settingsScopeSwitchID) {
					id = current
				}
			}
		case FocusTabBar:
			id = m.panes.tabs.TabsControl().ID()
		case FocusEditor:
			id = m.editor.screen.ID()
			if nb := m.activeNotebook(); nb != nil {
				id = nb.ID()
				if current := m.mainHost().Focused(); current != id && notebookOwnsFocus(nb, current) {
					id = current
				} else if ed := nb.Editor(); ed != nil && m.mainHost().Component(ed.ID()) != nil {
					id = ed.ID() // back in view, after a window that was too small for it
				}
			}
			if md := m.activeMarkdown(); md != nil && !md.PreviewRect().Empty() {
				current := m.mainHost().Focused()
				if live, ok := md.LiveFocus(current); ok {
					// The live view is the text: the toolbar keeps no focus
					// that typing would lose.
					id = live
				} else if md.ToolbarOwnsFocus(current) {
					if md.PreviewOwnsKeys() {
						id = current
					}
				} else if md.PreviewOwnsKeys() || md.Preview() != nil && m.transcriptFocus(md.Preview()) && md.Preview().HasActiveSelection() {
					id = md.PreviewFocus()
				}
			}
		case FocusLauncher:
			id = launcher.ScreenID
			if m.launcher.screen != nil && m.rootHost.Focused() == launcher.ScreenID {
				m.launcher.screen.SyncFocus()
			}
			if current := m.rootHost.Focused(); m.launcher.screen != nil && m.launcher.screen.OwnsFocus(current) {
				id = current
			}
		case FocusInput:
			if m.windowNavigationFocused() {
				id = m.mainHost().Focused()
			} else if m.emptyPaneActive() {
				g := m.ensureMainPanes().group(m.Win.ActiveGroup())
				id = g.empty.ID()
				if g.restore != nil {
					id = g.restore.focus(m.mainHost().Focused())
				}
			} else if image := m.activeImageView(); image != nil {
				id = image.ID()
				if current := m.mainHost().Focused(); strings.HasPrefix(string(current), string(image.ID())+"/") {
					id = current
				}
			} else if large := m.activeLargeView(); large != nil {
				id = large.FocusID()
			} else if pdf := m.activePDFView(); pdf != nil {
				// Keys move the pages; a focused toolbar button keeps focus.
				id = pdf.ID()
				if current := m.mainHost().Focused(); strings.HasPrefix(string(current), string(pdf.ID())+"/") {
					id = current
				}
			} else if scene := m.activeSceneView(); scene != nil {
				// Keys turn the view; a focused toolbar button keeps focus.
				id = scene.ID()
				if current := m.mainHost().Focused(); strings.HasPrefix(string(current), string(scene.ID())+"/") {
					id = current
				}
			} else if view := m.activeGitReview(); view != nil {
				// The content may be mounted in a pane window: read the
				// focus of the host that mounts it, not the shell's.
				id = view.screen.DocumentID()
				if current := m.hostFor(id).Focused(); strings.HasPrefix(string(current), string(view.screen.ID())+"/") {
					id = current
				}
			} else if content := m.activePanelTabContent(); content != nil {
				id = preferredFocus(content)
				if current := m.hostFor(id).Focused(); panelOwnsFocus(content, current) {
					id = current
				}
			} else if view := m.activeLocalDiff(); view != nil {
				id = view.screen.DocumentID()
				if current := m.hostFor(id).Focused(); current == view.screen.ID() || strings.HasPrefix(string(current), string(view.screen.ID())+"/") {
					id = current
				}
			} else {
				id = m.composer.screen.ID()
				if m.chat.screen != nil && m.chat.screen.HasActiveSelection() && m.transcriptFocus(m.chat.screen) {
					id = m.chat.screen.ID()
				}
			}
		default:
			id = m.chat.screen.ID()
		}
	}
	// The focused group may be mounted in a window: focus lives in exactly
	// one host, so the other paints no second caret.
	host := m.hostFor(id)
	m.rootHost.SetFocusActive(!m.terminals.blurred && m.focusedPopup() == nil && host == m.rootHost)
	var pane *ui.Host
	if m.Win != nil {
		pane = m.paneWindowHost(m.Win.ActiveGroup())
	}
	if host != m.rootHost {
		m.rootHost.Focus(ui.RootID)
	} else if pane != nil {
		pane.Focus(ui.RootID)
	}
	host.Focus(id)
}

func (m *App) syncFloatingTerminalFocus() {
	if m.overlayHost == nil {
		return
	}
	for _, e := range m.overlayHost.All() {
		if e == nil || e.Window == nil || !ui.IsTerminalOverlay(e.ID) {
			continue
		}
		id, ok := ui.TerminalIDFromOverlay(e.ID)
		if !ok {
			continue
		}
		screen := m.terminals.screens[id]
		if screen == nil {
			continue
		}
		w, ok := e.Window.Content.(*ui.WindowFrameWidget)
		if !ok || w.Host() == nil {
			continue
		}
		w.Host().Focus(screen.ID())
	}
}

// syncTerminalFocusReports tells each PTY child whether its pane owns input
// (DEC mode 1004 focus reporting). Idempotent: screens only write CSI I/O on
// an actual transition, so a per-frame sweep is safe and catches every focus
// path (dock toggle, floating focus, palette stealing keys, ...).
func (m *App) syncTerminalFocusReports() {
	focusedFloating := ""
	wmFocused := false
	if !m.terminals.blurred && m.windowManager != nil {
		if fw := m.focusedPopup(); fw != nil {
			wmFocused = true
			if ui.IsTerminalOverlay(ui.OverlayID(fw.ID)) {
				if id, ok := ui.TerminalIDFromOverlay(ui.OverlayID(fw.ID)); ok {
					focusedFloating = id
				}
			}
		}
	}
	dockActive := ""
	if !m.terminals.blurred && focusedFloating == "" && !wmFocused && m.terminalDockOwnsKeys() && m.terminals.dock != nil {
		dockActive = m.terminals.dock.ActiveID()
	}
	if !m.terminals.blurred && !wmFocused {
		if screen := m.mainTerminalOwnsKeys(); screen != nil {
			dockActive = screen.TermID()
		}
	}
	if focusedFloating != "" {
		m.terminals.lastUsedID = focusedFloating
	} else if dockActive != "" {
		m.terminals.lastUsedID = dockActive
	}
	for id, s := range m.terminals.screens {
		if s == nil {
			continue
		}
		s.SetTermFocused(id == focusedFloating || id == dockActive)
	}
}

// configureHeaderScreen pushes the header's presentation data. Width mirrors
// the header slot (terminal width minus the horizontal shell frame) so the
// right-aligned clock/usage runs stay inside the padded slot.
func (m *App) configureHeaderScreen() {
	if m.headerScreen == nil {
		return
	}
	// The elapsed clock is a source even on terminal-only publications. Do not
	// let a quiet tick queue freeze it during a continuous stream of PTY frames.
	if start := m.ws.StartTime(); !start.IsZero() {
		if second := int64(time.Since(start) / time.Second); second != m.headerClockSecond {
			m.headerClockSecond = second
			m.rootHost.MarkComponentPaint(m.headerScreen.ID())
		}
	}
	frame := m.frameInsets()
	headerW := m.width - frame.Left - frame.Right
	if m.phoneSideways() {
		headerW -= m.activityChromeWidth()
	}
	// One transport observation owns both the wordmark and its animation state.
	health := m.connectionHealth()
	left := m.statusHeaderLeftSegments()
	left[0] = shellheader.Wordmark(health.brand, panelchrome.NerdFont(m.Theme))
	if choices := m.agents.headerMenu; choices != nil {
		if !choices.current(m) {
			m.closeContextMenu()
		} else if choices.refresh != nil {
			choices.refresh()
		}
	}
	right := m.statusHeaderRightSegments()
	if health.away() {
		nerdFont := panelchrome.NerdFont(m.Theme)
		icon := "Remote"
		if nerdFont {
			icon = "\uf233"
		}
		left[0].Text = ui.IconText(icon, left[0].Text)
		right = append(right, health.signal(nerdFont))
	}
	nav := m.statusHeaderNavSegments()
	if m.phoneChrome() {
		left, nav, right = m.phoneBar(health, right)
	} else if m.compactShell() {
		nav = left[:1]
		nerd := panelchrome.NerdFont(m.Theme)
		menuIcon := ui.MenuIcon.ForFont(nerd)
		menu := shellheader.Segment{Text: ui.IconText(menuIcon, ""), Short: menuIcon, Tooltip: "Menu", Role: ui.ColorAccent, Action: "navigation.open"}
		back := shellheader.Segment{Text: "← Back", Role: ui.ColorFg, Action: "navigation.back"}
		left = []shellheader.Segment{menu}
		if m.sidebarHostVisible() {
			right = slices.DeleteFunc(right, func(s shellheader.Segment) bool {
				return s.Action != shellheader.ConnectionSignalAction
			})
			name := m.activity.view.Label()
			if m.activity.view == activityFiles {
				name = "Files"
			}
			nav = []shellheader.Segment{back}
			right = append([]shellheader.Segment{{Text: name, Role: ui.ColorFg}}, right...)
		} else if page := m.activeSettingsPage(); page != nil && !m.settingsWindowActive() && page.HasParent() {
			back.Action = "nav.back"
			left[0] = back
			right = slices.Insert(right, len(right)-signalSegments(right), menu)
		}
	}
	right = m.detailsHeader(right)
	if m.headerScreen.SetProjection(shellheader.Projection{
		ModelName: m.sessions.modelName,
		StartTime: m.ws.StartTime(),
		// No ViewLabel: the active agent already has its own window tab, so
		// the header stays on app + model only.
		Width:         headerW,
		LeftSegments:  left,
		NavSegments:   nav,
		RightSegments: right,
		Connection:    health.brand,
		Remote:        health.away(),
		Phone:         m.phoneChrome(),
	}) || m.headerScreen.NeedsAnimation() || m.headerScreen.LevelMoves(m.SpinFrame) {
		m.rootHost.MarkComponentPaint(m.headerScreen.ID())
	}
}

// signalSegments is 1 when the header ends with the connection signal, which
// stays the last item whatever else the header shows, else 0.
func signalSegments(right []shellheader.Segment) int {
	if n := len(right); n > 0 && right[n-1].Action == shellheader.ConnectionSignalAction {
		return 1
	}
	return 0
}

func (m *App) configureSidebarScreen() {
	if m.tree.screen != nil {
		maxW := max(m.width/2, 12)
		m.tree.screen.SetSplitMaxFirst(maxW)
	}
	if m.activity.list != nil {
		m.activity.list.SetSplitMaxFirst(m.sidebarWidthLimit())
	}
}

func (m *App) configurePaneChat(agentID string, view *mainPaneView, rect ui.Rect) {
	if view == nil || view.chat == nil {
		return
	}
	screen := view.chat
	if m.find.inChat() && m.find.transcript() != screen {
		// Another pane shows a different chat: the open search belongs to the
		// conversation it was started in.
		m.closeChatFind()
	}
	screen.SetAgentID(agentID)
	pad, inner := ui.ContentInset(rect.W, m.contentPad())
	layout := contentLayout{ContentW: rect.W, InnerW: inner, PadLR: pad}
	projection := m.subPaneProjections.Existing(agentID)
	if projection == nil {
		return
	}
	activeML := projection.renderer
	if rect.Empty() || screen == nil {
		return
	}
	if activeML == nil {
		return
	}

	innerW := layout.InnerW
	renderContentW, renderInnerW := layout.ContentW, innerW
	if m.mainViewResizeActive() {
		if view.reflowContentW == 0 {
			view.reflowContentW, view.reflowInnerW = renderContentW, renderInnerW
		} else {
			renderContentW, renderInnerW = view.reflowContentW, view.reflowInnerW
		}
	} else {
		view.reflowContentW, view.reflowInnerW = renderContentW, renderInnerW
	}
	if agentID == m.AgentView.ActiveID() {
		m.chat.reflowContentW, m.chat.reflowInnerW = renderContentW, renderInnerW
	}
	activity := m.ws.AgentActivity(agentID)
	if !activity.Active && m.composer.inputAdmissionPending(agentID) {
		// The submitted draft awaits the core's receipt. The chat status strip
		// owns that state; the composer only dims the exact pending draft.
		activity.Active = true
		activity.Status.Phase, activity.Status.Detail = statuscenter.AgentSending, ""
	}
	if row := activeML.MessageByID(activity.ThinkingID); row != nil {
		activity.ThinkingExpanded = row.SubPaneID != ""
	}
	screen.SetProjectPaths(m.fileLabels().Paths)
	screen.SetActivity(activity, m.SpinFrame)
	brief := m.chatBrief()
	activeML.SetBrief(brief)
	activeML.SetWorking(activity.Active)
	screen.SetLiveStep(activeML.LiveStep(), brief)
	m.searchChatFolds(screen, activeML)
	activeML.KeepSelected(screen.SelectedRows())
	// An empty compact composer already has one Stop target.
	stop := ""
	if agentID == m.activeAgentTabID() && (!m.compactShell() || m.compactPrimary().Action != "phone.stop") {
		stop = m.currentStopTarget(agentID).key()
	}
	screen.SetStopTarget(stop)
	screen.SetAsides(m.chatAsides(agentID))
	screen.SetShellAccess(shellAccessTarget(agentID, m.ws.ShellRights(agentID)))
	activeML.SetMessageActions(agentID, m.chat.speechAvailable, m.voice.reading, m.voice.activity == "", m.viewer.touch)
	screen.SetTurnReview(m.turnReview(projection, agentID, activity.Active))
	owner := m.ws.SessionForAgent(agentID)
	available := owner != nil && owner.AgentID == agentID && owner.CanIncognito && !activity.Active && activity.Status.TurnGeneration == 0
	screen.SetPrivacy(available, owner != nil && owner.Incognito, m.agents.privacyPending == agentID)
	if node := m.ws.AgentMgr().Node(agentID); node != nil {
		// The empty state shows Incognito as its picture and says what it
		// does; the app bar keeps the agent's name.
		title, hint := m.agentName(node), "Ask anything about this workspace."
		if owner != nil && owner.Incognito {
			title, hint = "Incognito chat", "This chat clears when you disconnect."
		}
		screen.SetEmptyState(title, hint, m.chatIcon(node))
	}
	chatH := rect.H - shellchat.ActivityRows(rect.H)

	var activeAgent *agentstate.State
	if node := m.ws.AgentMgr().Node(agentID); node != nil {
		activeAgent = node.State
	}
	activeTyping := false
	if activeAgent != nil {
		activeTyping = activeAgent.ComputeActiveTyping()
	}

	activeML.SetStreaming(activeAgent != nil && activeAgent.Streaming)
	activeML.SetSpinFrame(m.SpinFrame)
	activeML.SetActiveTyping(activeTyping)
	if center := m.ws.Status(); center != nil {
		if status, ok := center.Agent(agentID); ok {
			activeML.SetPhase(string(status.Phase))
		}
	}
	activeML.SetChatAreaBounds(rect.Y, chatH)
	activeML.SetContentPad(layout.PadLR)
	activeML.SetPhone(m.phoneChrome())
	activeML.SetSize(renderContentW, rect.H)
	activeML.BindScroll(screen.ScrollModel())

	embedded := m.subPaneProjections.ForOwner(agentID)
	// The first export renders inline subpanes, and that render is what sets
	// each pane's ScrollModel content/viewport. The nested-gutter nesting
	// level (does any pane reserve a scrollbar column?) depends on those
	// metrics, so it must be computed after this pass; otherwise a thinking
	// pane that just appeared on this frame computes nesting=0 and shows no
	// scrollbar until the next frame.
	snapshot := activeML.ExportMessageRowsSnapshot(renderInnerW)
	msgRows, paneLineMap, contentH := snapshot.Rows, snapshot.PaneLineMap, snapshot.ContentHeight

	paneGutters := embedded.BuildPaneGutters(paneLineMap, m)
	nestingLevel := 0
	for _, gutter := range paneGutters {
		if gutter.Visible && gutter.Scroll != nil {
			nestingLevel = 1
			break
		}
	}
	if activeML.SetPaneScrollbarWidth(nestingLevel * ui.ScrollbarWidth) {
		// The discovery pass above establishes each pane's vertical scroll
		// metrics. Re-export once when the horizontal gutter footprint changes
		// so the pane width and painted columns agree on this same frame.
		snapshot = activeML.ExportMessageRowsSnapshot(renderInnerW)
		msgRows, paneLineMap, contentH = snapshot.Rows, snapshot.PaneLineMap, snapshot.ContentHeight
		paneGutters = embedded.BuildPaneGutters(paneLineMap, m)
	}

	mainSBVisible := contentH > chatH
	// The renderer owns clock-sensitive rows (including idle cursor/recovery
	// clocks). Reuse this export's generation rather than reclassifying message
	// roles or repainting the whole static transcript on every shell tick.
	if view.chatFrame != m.SpinFrame && (view.chatSource != snapshot.SourceID || view.chatGeneration != snapshot.Generation || activity.Active) {
		m.rootHost.MarkSubtreePaint(screen.ID())
	}
	view.chatSource, view.chatGeneration, view.chatFrame = snapshot.SourceID, snapshot.Generation, m.SpinFrame

	composeParams := shellchat.ComposeParams{
		InnerW:        renderInnerW,
		PadLR:         layout.PadLR,
		Theme:         m.Theme,
		NestingLevel:  nestingLevel,
		MainSBVisible: mainSBVisible,
		SBInMargin:    m.phoneChrome(),
		PaneLineMap:   paneLineMap,
		PaneGutters:   paneGutters,
	}

	paint := shellchat.PaintParams{SourceID: snapshot.SourceID, Generation: snapshot.Generation, BaseGeneration: snapshot.BaseGeneration, ChangedIndices: snapshot.ChangedIndices, StructureChanged: snapshot.StructureChanged, Compose: composeParams, PaneLineMap: paneLineMap, OnPaneScroll: func(paneID string) { m.subPaneProjections.InvalidateSubPane(agentID, paneID) }, OnPaneScrollChain: func(ids []string) {
		chain := make([]string, 0, len(ids)+1)
		chain = append(chain, agentID)
		chain = append(chain, ids...)
		embedded.InvalidatePaneChain(chain)
	}, PaneRows: embedded.PaneRows}
	screen.SetMessages(msgRows, paint)
	if screen.FindWaiting() || m.viewer.ahead.unready && screen == m.chat.screen {
		activeML.SettleHistory()
	}
	if screen.TakeFindDirty() {
		m.hostFor(screen.ID()).MarkSubtreePaint(screen.ID())
	}
}

func (m *App) configureLauncherScreen() {
	if m.launcher.screen == nil || !m.launcherHostVisible() {
		return
	}
	m.launcher.screen.SetRegistry(m.actionRegistry)
	starting := m.launcher.screen.SetSessionStarting(m.userSessionStarting())
	changed := m.launcher.screen.SetChats(m.homeChats())
	changed = m.launcher.screen.SetPlace(m.launcherPlace()) || changed
	if changed || starting {
		m.rootHost.MarkLayout()
	}
	if m.launcher.screen.BrandShown() && m.launcher.screen.SetBrand(m.brandPicture(), m.brandRoom()) {
		m.rootHost.MarkComponentPaint(m.launcher.screen.ID())
	}
	if m.launcher.screen.SetAnimation(m.SpinFrame, time.Since(m.LastInteractionTime).Seconds()) || starting {
		// Visible clock-driven ink is a source mutation even when a terminal
		// owns input. Do not rely on the focused-caret clock damage path.
		m.rootHost.MarkComponentPaint(m.launcher.screen.ID())
	}
}

func (m *App) contextualHelpSegments() (prefix string, segs []ui.HintSegment) {
	if m.emptyPaneActive() && m.focusTarget() == FocusInput {
		if picker := m.ensureMainPanes().group(m.Win.ActiveGroup()).restore; picker != nil {
			escape := "back"
			if picker.list.Query() != "" {
				escape = "clear search"
			}
			return "", []ui.HintSegment{ui.ChordSeg("↑/↓", "choose"), ui.ChordSeg("Enter", "restore"), ui.ChordSeg("Esc", escape)}
		}
		return "", []ui.HintSegment{ui.ChordSeg("N", "new chat"), ui.ChordSeg("O", "open file"), ui.ChordSeg("R", "restore"), ui.ChordSeg("C", "close pane"), ui.ChordSeg("Tab", "choose"), ui.ChordSeg("Enter", "open")}
	}
	if m.windowManager != nil {
		if fw := m.focusedPopup(); fw != nil {
			switch fw.ID {
			case string(ui.OverlayFindReplace):
				// The in-buffer popup stays chrome-clean (no hint row):
				// hints live here in the dedicated bottom-right hint box.
				if m.find.replace != nil && m.find.replace.ReplaceMode {
					return "", []ui.HintSegment{
						ui.ActionSeg("replace.hint.replace"),
						ui.ActionSeg("replace.hint.replace-all"),
						ui.ActionSeg("find.hint.previous"),
						ui.ActionSeg("find.hint.filters"),
						ui.ActionSeg("overlay.close"),
					}
				}
				return "", []ui.HintSegment{
					ui.ActionSeg("find.hint.navigate"),
					ui.ActionSeg("find.hint.previous"),
					ui.ActionSeg("find.hint.filters"),
					ui.ActionSeg("overlay.close"),
				}
			case findInFilesWindowID, replaceInFilesWindowID:
				return "", []ui.HintSegment{
					ui.TextSeg("type to search"),
					ui.ActionSeg("list.preview.navigate"),
					ui.ActionSeg("list.open"),
					ui.ActionSeg("search.regex.toggle"),
					ui.ActionSeg("overlay.close"),
				}
			case string(ui.OverlayCommandPalette):
				return "", []ui.HintSegment{
					ui.TextSeg("navigate ↑↓"),
					ui.TextSeg("run Enter"),
					ui.ActionSeg("overlay.close"),
				}
			default:
				if fw.Focusable() {
					return "", []ui.HintSegment{ui.ActionSeg("overlay.close")}
				}
			}
		}
	}
	if m.settingsInputPage() != nil {
		return "", []ui.HintSegment{ui.TextSeg("next Tab"), ui.TextSeg("edit Enter")}
	}
	if m.sessionDeckFocused() {
		if panel := m.activeSessionDeck().deck.Active(); panel != nil {
			if screen, ok := panel.Content.(interface{ KeyHints() []ui.HintSegment }); ok {
				return "", screen.KeyHints()
			}
		}
		return "", []ui.HintSegment{
			ui.ActionSeg("focus.tab.next"),
			ui.ActionSeg("focus.tab.previous"),
			ui.ActionSeg("panel.previous"),
			ui.ActionSeg("panel.next"),
			ui.ActionSeg("panel.close"),
		}
	}
	if m.activeImageView() != nil && m.focusTarget() == FocusInput && !m.terminalOwnsKeys() {
		return "", imageViewerHelpSegments()
	}
	if m.activeSceneView() != nil && m.focusTarget() == FocusInput && !m.terminalOwnsKeys() {
		return "", modelViewerHelpSegments()
	}
	if pdf := m.activePDFView(); pdf != nil && m.focusTarget() == FocusInput && !m.terminalOwnsKeys() {
		return "", pdf.HelpSegments()
	}
	if m.activeLargeView() != nil && m.focusTarget() == FocusInput && !m.terminalOwnsKeys() {
		return "", largeHelpSegments()
	}
	switch m.focusTarget() {
	case FocusTree:
		if m.activity.view == activityAgents {
			prefix := "agents"
			if node := m.AgentView.ActiveNode(); node != nil && node.State != nil && node.State.Completed {
				prefix = "read-only agent review"
			}
			return prefix, []ui.HintSegment{
				ui.ActionSeg("list.navigate"),
				ui.ActionSeg("list.open"),
				ui.ActionSeg("view.focus.sidebar"),
			}
		}
		if m.Tree != nil && m.Tree.Model != nil && m.Tree.Model.FilterActive() {
			return "", []ui.HintSegment{
				ui.TextSeg("filter files"),
				ui.ActionSeg("list.navigate"),
				ui.ActionSeg("list.open"),
				ui.ActionSeg("launcher.filter.clear"),
			}
		}
		return "", []ui.HintSegment{
			ui.TextSeg("file tree"),
			ui.ActionSeg("list.navigate"),
			ui.ActionSeg("list.open"),
			ui.ActionSeg("launcher.filter"),
			ui.ActionSeg("view.focus.sidebar"),
		}
	case FocusLauncher:
		return "", m.launcherHelpSegments()
	case FocusTabBar:
		return "", []ui.HintSegment{
			ui.TextSeg("tab bar focused"),
			ui.ActionSeg("tabbar.previous"),
			ui.ActionSeg("tabbar.next"),
			ui.ActionSeg("tabbar.select"),
			ui.ActionSeg("tabbar.unfocus"),
		}
	}
	if m.OverlayState.IsOverlay() {
		return "", nil
	}
	if m.EditorState.ActiveView != "" && m.EditorState.Editor != nil && m.EditorState.Editor.IsOpen() {
		ed := m.EditorState.Editor
		// Title() already carries the unsaved marker as a prefix; appending a
		// second dot here produced "name ● ●".
		title := ed.Title()
		prefix = fmt.Sprintf(
			"%s  %d:%d  %dL",
			title,
			ed.CursorLine()+1,
			ed.CursorCol()+1,
			ed.LineCount(),
		)
		if blame := ed.CursorBlameSummary(); blame != "" {
			prefix += "  " + blame
		}
		errs, warns, info := ed.DiagnosticCounts()
		if counts := ui.DiagnosticSummary(errs, warns, info, panelchrome.NerdFont(m.Theme)); counts != "" {
			prefix += "  " + counts
		} else if label := m.ws.LSPMgr().ProjectInsights().Language.Label; label != "" {
			prefix += "  " + label
		}
		if m.actionRegistry != nil {
			segs = []ui.HintSegment{
				ui.ActionSeg("file.save"),
				ui.ActionSeg("edit.undo"),
				ui.ActionSeg("edit.redo"),
				ui.ActionSeg("editor.close"),
			}
		} else {
			segs = []ui.HintSegment{
				ui.ChordSeg("Ctrl+S", "save"),
				ui.ChordSeg("Ctrl+Z", "undo"),
				ui.ChordSeg("Ctrl+Y", "redo"),
				ui.ChordSeg("Esc", "close"),
			}
		}
		return prefix, segs
	}
	if node := m.AgentView.ActiveNode(); node != nil && node.State != nil && node.State.Completed {
		return "read-only agent review", []ui.HintSegment{
			ui.TextSeg("scroll ↑↓"),
			ui.ActionSeg("view.focus.sidebar"),
		}
	}
	return "", m.composer.input.ContextHelpSegments()
}
