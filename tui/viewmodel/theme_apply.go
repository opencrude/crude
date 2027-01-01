package viewmodel

import (
	"crude/core/shellport"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/setting"
)

// themeConsumerID names a theme sink that ApplyThemePreset must update.
// The anti-regression test requires every ID in requiredThemeConsumerIDs to
// appear in the snapshot after a preset switch, and every non-nil *ui.Host
// field on App to be covered by a registered consumer (rootHost covers the
// whole shell tree via Host.SetTheme + applyTokenSet).
type themeConsumerID string

const (
	themeConsumerAppTheme           themeConsumerID = "app.Theme"
	themeConsumerRenderCtx          themeConsumerID = "renderCtx"
	themeConsumerRootHost           themeConsumerID = "rootHost"
	themeConsumerSessionProjections themeConsumerID = "sessionProjections"
	themeConsumerSubPaneProjections themeConsumerID = "subPaneProjections"
	themeConsumerSidebarScreen      themeConsumerID = "sidebarScreen"
	themeConsumerLauncherScreen     themeConsumerID = "launcherScreen"
	themeConsumerHeaderScreen       themeConsumerID = "headerScreen"
	themeConsumerTabScreen          themeConsumerID = "tabScreen"
	themeConsumerInputScreen        themeConsumerID = "inputScreen"
	themeConsumerInputModel         themeConsumerID = "Input"
	themeConsumerChatScreen         themeConsumerID = "chatScreen"
	themeConsumerEditorScreen       themeConsumerID = "editorScreen"
	themeConsumerEditorTokens       themeConsumerID = "EditorState.Editor"
	themeConsumerComparisons        themeConsumerID = "comparisonScreens"
	themeConsumerFindInFiles        themeConsumerID = "findInFiles"
	themeConsumerFilePicker         themeConsumerID = "FilePicker"
	themeConsumerOpenOverlays       themeConsumerID = "openOverlays"
	themeConsumerPictures           themeConsumerID = "pictures"
)

// themeConsumer is one named sink ApplyThemePreset visits.
type themeConsumer struct {
	id    themeConsumerID
	apply func(th *theme.Theme)
	read  func() *theme.Theme
}

// applyThemeFrame overlays persisted presentation preferences onto a freshly
// built preset theme. Called wherever a preset is applied to the live shell so
// the user's frame and explicit Nerd Font choice survive every theme rebuild
// (startup, settings save, cancel-to-saved, and config.json hot reload).
func (m *App) applyThemeFrame(th *theme.Theme) {
	if m == nil || th == nil || m.ws == nil {
		return
	}
	applyThemePreferences(th, m.ws.LoadAppSettings())
	th.Spacing.Gutter = m.viewer.gutter
	if m.viewerNerdFont() {
		// The font of the browser page has the icons and Crude's own symbols.
		drawn := true
		th.Tree.Config.UseNerdFont, th.Tree.Config.UseCrudeFont = &drawn, &drawn
	}
}

func applyThemePreferences(th *theme.Theme, settings setting.App) {
	if th == nil {
		return
	}
	cfg := settings.Theme
	th.Spacing.Frame = theme.Insets{
		Top:    clampFramePad(cfg.PadTopOrDefault()),
		Right:  clampFramePad(cfg.PadRightOrDefault()),
		Bottom: clampFramePad(cfg.PadBottomOrDefault()),
		Left:   clampFramePad(cfg.PadLeftOrDefault()),
	}
	th.Tree.Config.ShowIcons = settings.UI.ShowIconsOrDefault()
	th.Tree.Config.ShowGitStatus = settings.UI.ShowGitStatusOrDefault()
	th.Tree.Config.ShowDiagnostics = settings.UI.ShowDiagnosticsOrDefault()
	th.Tree.Config.UseNerdFont = settings.UI.UseNerdFont
}

// clampFramePad bounds a frame padding to a sane range: paddings are blank
// cells, so anything beyond the terminal size is meaningless and negative
// values are configuration noise.
func clampFramePad(n int) int {
	if n < 0 {
		return 0
	}
	if n > 20 {
		return 20
	}
	return n
}

// applyWorkspaceFrame is the workspace-first form of applyThemeFrame for
// startup, where the initial theme is built before the App exists.
func applyWorkspaceFrame(th **theme.Theme, ws shellport.Workspace) {
	if th == nil || *th == nil || ws == nil {
		return
	}
	applyThemePreferences(*th, ws.LoadAppSettings())
}

// applyThemePreset replaces the live theme from a named preset and refreshes
// TUI projections that retain theme-derived tokens.
func (m *App) applyThemePreset(preset string) {
	m.ApplyThemePreset(preset)
}

// ApplyThemePreset is the exported theme switch used by app-layer hot-reload
// and settings live preview. It walks the single enumerable consumer list so
// new surfaces cannot silently miss updates.
func (m *App) ApplyThemePreset(preset string) {
	if m == nil {
		return
	}
	m.publishPreset(m.displayPreset(preset))
}

func (m *App) displayPreset(preset string) *theme.Theme {
	th := ui.ThemeFromPreset(preset)
	m.applyThemeFrame(th)
	th.Lines = th.Lines || m.terminals.images.fewColors
	th.Shapes = m.shapeMode()
	return th
}

func (m *App) publishPreset(th *theme.Theme) {
	// wheelHost borrows an existing mounted Host; it owns no theme. End its
	// gesture before the actual root/window owners republish themed geometry.
	m.setWheelHost(nil)
	m.applyTheme(th)
}

// shapeMode translates the renderer's capabilities once. Neither the font,
// the pointing device nor the terminal name establishes graphics support.
func (m *App) shapeMode() theme.ShapeMode {
	if m.viewer.hosted != nil && m.viewer.hosted.ShapeCells {
		return theme.ShapeCells
	}
	if m.terminalGraphics().CanDrawCurves() {
		return theme.RasterCurves
	}
	return theme.SquareShapes
}

// refreshDisplayTheme publishes paint changes to mounted and retained hosts
// together. Repeated size and capability replies do not rebuild the theme.
func (m *App) refreshDisplayTheme() {
	if m.Theme == nil {
		return
	}
	shapes := m.shapeMode()
	lines := m.terminals.images.fewColors
	if !lines && m.Theme.Lines {
		lines = theme.FromPreset(m.Theme.Name).Lines
	}
	if m.Theme.Shapes == shapes && m.Theme.Lines == lines {
		return
	}
	th := *m.Theme
	th.Lines, th.Shapes = lines, shapes
	m.applyTheme(&th)
}

func (m *App) applyTheme(th *theme.Theme) {
	for _, c := range m.themeConsumers() {
		if c.apply != nil {
			c.apply(th)
		}
	}
	// Invalidate every colour-holding render cache. Theme switches must not
	// reuse ANSI/chroma/message pixels painted under the previous palette.
	m.framePresented = false
	if m.mainSurf != nil {
		m.mainSurf.Buffer().Clear()
	}
}

// themeConsumers returns the authoritative list of theme sinks. This is the
// only place persistent surfaces should be wired for preset changes.
func (m *App) themeConsumers() []themeConsumer {
	return []themeConsumer{
		{
			id: themeConsumerAppTheme,
			apply: func(th *theme.Theme) {
				m.Theme = th
			},
			read: func() *theme.Theme { return m.Theme },
		},
		{
			id: themeConsumerRenderCtx,
			apply: func(th *theme.Theme) {
				if m.renderCtx != nil {
					m.renderCtx.Theme = th
				}
			},
			read: func() *theme.Theme {
				if m.renderCtx == nil {
					return nil
				}
				return m.renderCtx.Theme
			},
		},
		{
			id: themeConsumerRootHost,
			apply: func(th *theme.Theme) {
				if m.rootHost != nil {
					m.rootHost.SetTheme(th)
					if m.footerScreen != nil {
						// The host does not reach it before the first layout, and
						// the terminal reports its colors before that.
						m.footerScreen.SetTokens(m.rootHost.Tokens())
					}
				}
			},
			read: func() *theme.Theme {
				if m.rootHost == nil {
					return nil
				}
				return m.rootHost.Theme()
			},
		},
		{
			id: themeConsumerSessionProjections,
			apply: func(th *theme.Theme) {
				if m.sessions.projections != nil {
					m.sessions.projections.SetTheme(th)
				}
				for _, state := range m.agents.prompts {
					if state.confirmation != nil {
						state.confirmation.SetTokens(ui.NewTokenSet(th))
					}
					if state.question != nil {
						state.question.SetTokens(ui.NewTokenSet(th))
					}
				}
			},
			read: func() *theme.Theme {
				if m.sessions.projections == nil {
					return nil
				}
				return m.sessions.projections.Theme()
			},
		},
		{
			// Pictures follow the theme: an SVG draws its color scheme and
			// its currentColor, and transparent pixels blend with the
			// background. New sources draw every picture again.
			id: themeConsumerPictures,
			apply: func(*theme.Theme) {
				m.refreshPictures()
			},
			read: func() *theme.Theme { return m.images.pictures.drawn.theme },
		},
		{
			id: themeConsumerSubPaneProjections,
			apply: func(th *theme.Theme) {
				if m.subPaneProjections != nil {
					m.subPaneProjections.SetTheme(th)
				}
			},
			read: func() *theme.Theme {
				if m.subPaneProjections == nil {
					return nil
				}
				return m.subPaneProjections.Theme()
			},
		},
		{
			id: themeConsumerSidebarScreen,
			apply: func(th *theme.Theme) {
				if m.tree.screen != nil {
					m.tree.screen.SetTheme(th)
				}
				if m.activity.bar != nil {
					m.activity.bar.SetTheme(th)
				}
				if m.activity.list != nil {
					m.activity.list.SetTheme(th)
				}
				if m.git.panel != nil {
					m.git.panel.SetTheme(th)
				}
				if m.hub.screen != nil {
					m.hub.screen.SetTokens(ui.NewTokenSet(th))
				}
				for _, s := range m.terminals.screens {
					if s != nil {
						s.SetTheme(th)
					}
				}
				if m.terminals.dock != nil {
					m.terminals.dock.SetTheme(th)
				}
			},
			read: func() *theme.Theme {
				if m.rootHost == nil {
					return nil
				}
				return m.rootHost.Theme()
			},
		},
		{
			id: themeConsumerLauncherScreen,
			apply: func(th *theme.Theme) {
				if m.launcher.screen != nil {
					m.launcher.screen.SetTokens(ui.NewTokenSet(th))
				}
			},
			read: func() *theme.Theme {
				if m.rootHost == nil {
					return nil
				}
				return m.rootHost.Theme()
			},
		},
		{
			id: themeConsumerHeaderScreen,
			apply: func(th *theme.Theme) {
				if m.headerScreen != nil {
					m.headerScreen.SetTheme(th)
				}
			},
			read: func() *theme.Theme {
				if m.rootHost == nil {
					return nil
				}
				return m.rootHost.Theme()
			},
		},
		{
			id: themeConsumerTabScreen,
			apply: func(th *theme.Theme) {
				if m.panes.tabs != nil {
					m.panes.tabs.SetTheme(th)
				}
			},
			read: func() *theme.Theme {
				if m.rootHost == nil {
					return nil
				}
				return m.rootHost.Theme()
			},
		},
		{
			id: themeConsumerInputScreen,
			apply: func(th *theme.Theme) {
				if m.composer.screen != nil {
					m.composer.screen.SetTheme(th)
				}
			},
			read: func() *theme.Theme {
				if m.rootHost == nil {
					return nil
				}
				return m.rootHost.Theme()
			},
		},
		{
			id: themeConsumerInputModel,
			apply: func(th *theme.Theme) {
				m.composer.input.SetTheme(th)
			},
			read: func() *theme.Theme { return m.Theme },
		},
		{
			id: themeConsumerChatScreen,
			apply: func(th *theme.Theme) {
				if m.chat.screen != nil {
					m.chat.screen.SetTheme(th)
				}
			},
			read: func() *theme.Theme {
				if m.rootHost == nil {
					return nil
				}
				return m.rootHost.Theme()
			},
		},
		{
			id: themeConsumerEditorScreen,
			apply: func(th *theme.Theme) {
				if m.editor.screen != nil {
					m.editor.screen.SetTheme(th)
				}
			},
			read: func() *theme.Theme {
				if m.rootHost == nil {
					return nil
				}
				return m.rootHost.Theme()
			},
		},
		{
			id: themeConsumerEditorTokens,
			apply: func(th *theme.Theme) {
				if m.EditorState != nil && m.EditorState.Editor != nil {
					m.EditorState.Editor.SetTheme(th)
				}
				if m.EditorState != nil {
					for _, view := range m.EditorState.Views {
						if view.Editor != nil && view.Editor != m.EditorState.Editor {
							view.Editor.SetTheme(th)
						}
					}
				}
			},
			read: func() *theme.Theme {
				if m.EditorState != nil && m.EditorState.Editor != nil {
					return m.EditorState.Editor.Theme()
				}
				return m.Theme
			},
		},
		{
			id: themeConsumerComparisons,
			apply: func(th *theme.Theme) {
				for _, view := range m.git.reviews {
					view.screen.SetTheme(th)
				}
				for _, view := range m.comparison.localDiffs {
					view.screen.SetTheme(th)
				}
			},
			read: func() *theme.Theme { return m.Theme },
		},
		{
			id: themeConsumerFindInFiles,
			apply: func(th *theme.Theme) {
				if m.find.inFiles != nil {
					m.find.inFiles.SetTokens(ui.NewTokenSet(th))
				}
			},
			read: func() *theme.Theme { return m.Theme },
		},
		{
			id: themeConsumerFilePicker,
			apply: func(th *theme.Theme) {
				if m.FilePicker != nil {
					m.FilePicker.SetTokens(ui.NewTokenSet(th))
				}
			},
			read: func() *theme.Theme { return m.Theme },
		},
		{
			id: themeConsumerOpenOverlays,
			apply: func(th *theme.Theme) {
				m.applyThemeToOpenOverlays(th)
			},
			read: func() *theme.Theme {
				if m.renderCtx == nil {
					return nil
				}
				return m.renderCtx.Theme
			},
		},
	}
}

// applyThemeToOpenOverlays pushes the new theme into every open floating
// window host and marks content dirty so chrome repaints immediately
// (FloatingWindow caches painted surfaces until contentDirty).
func (m *App) applyThemeToOpenOverlays(th *theme.Theme) {
	if m == nil || th == nil || m.windowManager == nil {
		return
	}
	for _, fw := range m.windowManager.Windows() {
		if fw == nil {
			continue
		}
		applyThemeToFloatingContent(fw, th)
		fw.MarkContentDirty()
	}
	// The open menu may need to exchange pin glyphs and text labels.
	m.refreshUsageMenu()
}

func applyThemeToFloatingContent(fw *wm.FloatingWindow, th *theme.Theme) {
	if fw == nil || fw.Content == nil || th == nil {
		return
	}
	switch c := fw.Content.(type) {
	case *ui.WindowFrameWidget:
		if c != nil && c.Host() != nil {
			c.Host().SetTheme(th)
		}
	case *ui.ComponentWidget:
		if c != nil && c.Host() != nil {
			c.Host().SetTheme(th)
		}
	case interface{ Host() *ui.Host }:
		if h := c.Host(); h != nil {
			h.SetTheme(th)
		}
	case interface{ SetTheme(*theme.Theme) }:
		c.SetTheme(th)
	case interface{ SetTokens(*ui.TokenSet) }:
		c.SetTokens(ui.NewTokenSet(th))
	}
}

// themePresetFromSettings resolves the active theme preset from app settings.
func themePresetFromSettings(s setting.App) string {
	if s.Theme.Preset != "" {
		return s.Theme.Preset
	}
	return theme.PresetName(nil)
}
