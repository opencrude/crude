package startup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/projectpath"
	"crude/core/shellport"
	"crude/internal/elevation"
	"crude/internal/termstream"
	"crude/tui/cell"
	"crude/tui/compositor"
	"crude/tui/filetree"
	"crude/tui/hostterm"
	"crude/tui/screens/filepicker"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/types/usertext"
)

const requestTimeout = 20 * time.Second
const retainedEntryLimit = 4096

var errSaveUnanswered = errors.New("could not save settings: no response after 20 seconds")

// Selection retains recovery context across the detached startup boundary.
type Selection struct {
	Root   string
	Issues []statuscenter.OperationIssue
}

// Run returns a freshly inspected project root, or an empty root on Quit.
// Every accepted read is cancelled and joined before the caller attaches.
// A hosted viewer (a paired browser) runs the page on its terminal, with
// its icons, its pointing device and its on-screen keyboard; nil is this
// process's console.
func Run(ctx context.Context, service shellport.Startup, initial coreprotocol.StartupSnapshot, viewer *hostterm.Terminal) (Selection, error) {
	m := newModel(ctx, service, initial, viewer)
	var options []tea.ProgramOption
	if viewer != nil {
		options = viewer.ProgramOptions()
	}
	_, err := tea.NewProgram(m, append(options, tea.WithContext(ctx), tea.WithWidthMethod(ansi.GraphemeWidth))...).Run()
	return m.finish(), err
}

// commandOwner prevents queued Tea commands from starting after shutdown and
// joins only commands which actually started, not commands Tea never dispatched.
type commandOwner struct {
	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

func (o *commandOwner) command(ctx context.Context, fn func(context.Context) tea.Msg) tea.Cmd {
	return func() tea.Msg {
		o.mu.Lock()
		if o.closed || ctx.Err() != nil {
			o.mu.Unlock()
			return nil
		}
		o.wg.Add(1)
		o.mu.Unlock()
		defer o.wg.Done()
		return fn(ctx)
	}
}

type browseResult struct {
	target *filepicker.Screen
	intent filepicker.IntentToken
	gen    uint64
	path   string
	offset int
	expand bool
	page   coreprotocol.StartupBrowseResult
	err    error
}
type searchResult struct {
	target *filepicker.Screen
	intent filepicker.IntentToken
	gen    uint64
	query  string
	model  *filetree.Model
	items  []ui.TreeItem
	notice string
	err    error
}
type inspectResult struct {
	gen      uint64
	target   *filepicker.Screen
	intent   filepicker.IntentToken
	snapshot coreprotocol.StartupSnapshot
	err      error
}
type createFolderResult struct {
	target *filepicker.Screen
	intent filepicker.IntentToken
	gen    uint64
	path   string
	name   string
	err    error
}
type savedMsg struct{ err error }
type tickMsg struct{}

// introductionSave owns the one accepted save and retains its reply even if
// Tea exits before it can deliver the command's message.
type introductionSave struct {
	start  sync.Once
	ctx    context.Context
	cancel context.CancelFunc
	send   func() savedMsg
	done   chan struct{}
	reply  savedMsg
}

func (s *introductionSave) await() savedMsg {
	s.start.Do(func() {
		go func() {
			defer s.cancel()
			s.reply = s.send()
			close(s.done)
		}()
	})
	select {
	case <-s.done:
		return s.reply
	case <-s.ctx.Done():
		// The reply and the deadline may both be ready when the chooser
		// closes. An observed reply takes precedence over a timeout.
		select {
		case <-s.done:
			return s.reply
		default:
			return savedMsg{err: errSaveUnanswered}
		}
	}
}

// Model is a standalone Tea model, exposed for native host and visual tests.
// Close must be called after a program using NewModel exits.
type Model struct {
	service       shellport.Startup
	ctx           context.Context
	cancel        context.CancelFunc
	saveParent    context.Context
	save          *introductionSave
	owner         commandOwner
	requestCancel context.CancelFunc
	gen           uint64
	initial       coreprotocol.StartupSnapshot
	root          *screen
	host          *ui.Host
	comp          *compositor.Compositor
	surf          *surface.Surface
	picker        *filepicker.Screen
	menu          *folderPopup
	result        string
	issues        []statuscenter.OperationIssue
	browseRoot    string
	closed        bool
	pagePath      string
	nextOffset    int
	pageExpand    bool
	retained      int
	pageEntries   []filepicker.Entry
	// viewer is the hosted terminal of a paired browser, or nil.
	viewer   *hostterm.Terminal
	keyboard hostterm.KeyboardPolicy
	screen   ui.PhoneScreen // tells a phone on its side from a tablet
}

func NewModel(ctx context.Context, service shellport.Startup, initial coreprotocol.StartupSnapshot) *Model {
	return newModel(ctx, service, initial, nil)
}

func newModel(ctx context.Context, service shellport.Startup, initial coreprotocol.StartupSnapshot, viewer *hostterm.Terminal) *Model {
	saveParent := ctx
	ctx, cancel := context.WithCancel(ctx)
	th := theme.FromPreset(initial.Theme.Preset)
	th.Tree.Config.UseNerdFont = initial.NerdFont
	if viewer != nil && viewer.NerdFont {
		// The browser ships a font with Nerd Font icons.
		nerdFont := true
		th.Tree.Config.UseNerdFont = &nerdFont
	}
	m := &Model{service: service, ctx: ctx, cancel: cancel, saveParent: saveParent, initial: initial, browseRoot: initial.Root, nextOffset: -1}
	m.picker = filepicker.New(th)
	m.root = newScreen(th, m.picker, initial)
	m.addIssues(initial.Issues...)
	m.host = ui.NewHost(th, m.root)
	m.picker.SetFocusHandler(func(id ui.ComponentID) { m.layout(); m.host.Focus(id) })
	m.comp = compositor.NewCompositor(80, 24)
	m.surf = surface.NewSurface("startup", 80, 24, cell.BlankCell(ui.NewTokenSet(th).Color(ui.ColorBg)))
	m.host.Resize(80, 24)
	m.layout()
	if initial.ShowIntroduction {
		m.host.Focus(goID)
	} else {
		m.focusFirstChoice()
	}
	if m.viewer = viewer; viewer != nil {
		m.host.SetCoarsePointer(viewer.Touch())
		m.keyboard.SetShown(viewer.KeyboardShown())
		m.host.SetCaretHidden(viewer.Touch() && !m.keyboard.Typing())
	}
	return m
}

func (m *Model) Init() tea.Cmd { return tick() }

// syncPhoneScreen gives a phone on its side the phone layout.
func (m *Model) syncPhoneScreen() {
	m.host.SetPhoneScreen(m.viewer != nil && m.viewer.Touch() && m.screen.Sideways())
}
func tick() tea.Cmd {
	return tea.Tick(400*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{} })
}
func (m *Model) Result() string { return m.result }

// Issues returns detached recovery context. Call Close first for late save results.
func (m *Model) Issues() []statuscenter.OperationIssue {
	return append([]statuscenter.OperationIssue(nil), m.issues...)
}

func (m *Model) finish() Selection {
	m.Close()
	return Selection{Root: m.Result(), Issues: m.Issues()}
}

func (m *Model) addIssues(issues ...statuscenter.OperationIssue) {
	for _, issue := range issues {
		duplicate := slices.Contains(m.issues, issue)
		if !duplicate {
			m.issues = append(m.issues, issue)
		}
	}
	m.root.setIssues(m.issues)
}

func (m *Model) saved(v savedMsg) {
	if v.err != nil {
		m.addIssues(statuscenter.OperationIssue{
			Title:   "Introduction choice was not saved",
			Summary: "The introduction can appear again when you start Crude.",
			Detail:  v.err.Error(), Guidance: "Check application settings before you start Crude again.",
			Target: statuscenter.RepairSettings, Path: "onboarding.introduction_completed",
		})
	}
}

// Close cancels and joins reads and bounds the wait for the accepted save.
func (m *Model) Close() {
	m.owner.mu.Lock()
	m.owner.closed = true
	m.owner.mu.Unlock()
	m.cancel()
	m.owner.wg.Wait()
	// Completing the introduction accepts one bounded save attempt. Fast Quit
	// must not cancel it merely because no Tea worker started it yet.
	// The wait is bounded by the save's own request deadline, so a service that
	// ignores cancellation cannot hold the handoff past it.
	if m.save != nil {
		m.saved(m.save.await())
		m.save = nil
	}
	m.closed = true
}

// startupTitle names the window before a project is open. The shell replaces it
// with the workspace name once one is chosen.
const startupTitle = "Crude"

func (m *Model) layout() { m.host.MarkLayout(); m.host.Layout() }

func (m *Model) View() tea.View {
	m.layout()
	m.host.SetFrame(int(time.Now().UnixMilli()))
	m.comp.BeginFrame()
	m.comp.Root().AddChild(m.surf)
	m.host.Paint(m.surf.Buffer())
	tokens := m.root.tokens
	for _, box := range m.host.RoundBoxes(nil) {
		ui.PaintCornerSteps(m.surf.Buffer(), box.Rect, tokens, tokens.Color(ui.ColorBg))
	}
	if menu := m.menu; menu != nil {
		menu.frame.Render(menu.surface, nil)
		m.comp.Root().AddChild(menu.surface)
	}
	m.comp.Composite()
	v := tea.NewView(m.comp.Present())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.ReportFocus = true
	v.KeyboardEnhancements = ui.KeyboardEnhancements()
	// The welcome screen is the first frame a new user sees, so the window and
	// its taskbar icon must already carry the product name.
	v.WindowTitle = elevation.Title(startupTitle)
	v.IconName = v.WindowTitle
	return v
}

func (m *Model) stopRequest() {
	if m.requestCancel != nil {
		m.requestCancel()
		m.requestCancel = nil
	}
	m.gen++
}
func (m *Model) request() (context.Context, uint64) {
	m.stopRequest()
	ctx, cancel := context.WithTimeout(m.ctx, requestTimeout)
	m.requestCancel = cancel
	return ctx, m.gen
}
func (m *Model) pickerCurrent(target *filepicker.Screen, intent filepicker.IntentToken, gen uint64) bool {
	return !m.closed && m.root.mode == picking && target == m.picker && gen == m.gen && target.OpenEpoch() == intent.Epoch && target.IntentSequence() == intent.Sequence
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.closed {
		return m, nil
	}
	msg = ui.NormalizeKeyMsg(msg)
	if m.viewer != nil {
		switch v := msg.(type) {
		case hostterm.ViewerMsg:
			m.host.SetCoarsePointer(v.Touch)
			m.syncPhoneScreen()
			m.keyboard.Reset()
			m.host.SetCaretHidden(v.Touch && !m.keyboard.Typing())
			m.layout()
			return m, nil
		case hostterm.KeyboardMsg:
			m.keyboard.SetShown(v.Shown)
			m.host.SetCaretHidden(m.viewer.Touch() && !m.keyboard.Typing())
			return m, nil
		case hostterm.GestureMsg:
			// Back leaves the folder picker or the search. The list of
			// workspaces is the first screen: Back never ends it, which Esc
			// does.
			switch {
			case v.Name != termstream.GestureBack:
			case m.root.mode == picking:
				return m, func() tea.Msg { return tea.KeyPressMsg{Code: tea.KeyEsc} }
			case m.root.searching:
				m.root.search.SetValue("")
				m.root.listWorkspaces()
				m.focusFirstChoice()
				m.syncSearch()
			}
			return m, nil
		case tea.MouseClickMsg:
			if v.Button == tea.MouseLeft && m.viewer.Touch() {
				m.keyboard.Press(m.host.TextAt(v.X, v.Y))
			}
		}
		defer m.syncKeyboard(msg)
	}
	if m.root.mode == picking {
		if cmd, ok := m.folderMenuInput(msg); ok {
			return m, cmd
		}
	}
	switch v := msg.(type) {
	case tea.BlurMsg:
		m.host.SetFocusActive(false)
		m.host.CancelPointerCapture()
		return m, nil
	case tea.FocusMsg:
		m.host.SetFocusActive(true)
		return m, nil
	case tea.WindowSizeMsg:
		w, h := max(0, v.Width), max(0, v.Height)
		m.screen.Resize(w, h, m.keyboard.Shown())
		m.syncPhoneScreen()
		m.host.Resize(w, h)
		m.comp.Resize(w, h)
		m.surf.Resize(w, h)
		m.layout()
		return m, nil
	case tickMsg:
		return m, tick()
	case savedMsg:
		m.saved(v)
		m.layout()
		return m, nil
	case filepicker.NavigateMsg:
		if v.ValidFor(m.picker) {
			return m, m.browse(v.Path, 0, false, v.Intent())
		}
		return m, nil
	case filepicker.LoadMsg:
		if v.ValidFor(m.picker) {
			return m, m.browse(v.Path, 0, true, v.Intent())
		}
		return m, nil
	case filepicker.SearchMsg:
		if v.ValidFor(m.picker) {
			return m, m.search(v)
		}
		return m, nil
	case filepicker.CreateFolderMsg:
		if v.ValidFor(m.picker) {
			return m, m.createFolder(v)
		}
		return m, nil
	case filepicker.SelectMsg:
		if v.ValidFor(m.picker) {
			return m, m.inspect(v.Path, m.picker, v.Intent())
		}
		return m, nil
	case filepicker.CancelMsg:
		if v.ValidFor(m.picker) {
			m.leavePicker()
		}
		return m, nil
	case filepicker.MenuMsg:
		if v.Screen == m.picker && m.picker.IsOpen() {
			m.openPickerMenu(v)
		}
		return m, nil
	case filepicker.SortChangedMsg:
		m.layout()
		return m, nil
	case browseResult:
		if !m.pickerCurrent(v.target, v.intent, v.gen) {
			return m, nil
		}
		m.requestCancel()
		m.requestCancel = nil
		if v.err != nil {
			m.picker.FailAsyncDirectoryLoadFor(v.intent, v.err)
			m.root.more.SetDisabled(m.nextOffset < 0)
			return m, nil
		}
		if v.page.NextOffset >= 0 && v.page.NextOffset <= v.offset {
			m.picker.FailAsyncDirectoryLoadFor(v.intent, errors.New("folder listing did not advance. Retry navigation"))
			return m, nil
		}
		entries := make([]filepicker.Entry, 0, min(len(v.page.Entries), retainedEntryLimit))
		for _, e := range v.page.Entries {
			if e.IsDir && len(entries) < retainedEntryLimit {
				entries = append(entries, filepicker.Entry{Name: e.Name, Path: e.Path, IsDir: true, IsSymlink: e.IsSymlink, ModTime: e.ModTime})
			}
		}
		previousPageSize := 0
		if v.offset > 0 {
			previousPageSize = len(m.pageEntries)
			if len(m.pageEntries)+len(entries) > retainedEntryLimit {
				m.picker.CancelAsyncDirectoryLoadFor(v.intent)
				m.nextOffset = -1
				m.root.pickerNotice = "Folder display limit reached. Enter a more specific path to continue."
				return m, nil
			}
			entries = append(append([]filepicker.Entry(nil), m.pageEntries...), entries...)
		}
		if !v.expand {
			m.retained = 0
			previousPageSize = 0
		}
		if m.retained-previousPageSize+len(entries) > retainedEntryLimit {
			m.picker.SetDirectory(v.path, entries)
			m.retained = 0
			previousPageSize = 0
			v.expand = false
			m.root.pickerNotice = "Expanded listing limit reached; browsing this folder directly."
		} else {
			m.picker.CompleteAsyncDirectoryLoadFor(v.intent, v.path, entries)
		}
		if !v.expand {
			m.picker.SetLocations(v.page.Drives, v.page.Places)
		}
		m.retained += len(entries) - previousPageSize
		m.pagePath = v.path
		m.pageEntries = entries
		m.nextOffset = v.page.NextOffset
		m.pageExpand = v.expand
		if v.page.Truncated && v.page.NextOffset < 0 {
			m.root.pickerNotice = "Folder scan limit reached. Enter a more specific path to continue."
		}
		m.root.path.SetValue(m.picker.Current())
		m.browseRoot = m.picker.Current()
		m.root.more.SetDisabled(m.nextOffset < 0)
		m.layout()
		return m, nil
	case searchResult:
		if !m.pickerCurrent(v.target, v.intent, v.gen) {
			return m, nil
		}
		m.requestCancel()
		m.requestCancel = nil
		if v.err != nil {
			m.picker.SetError(errors.New(usertext.Failure("Could not search the folders", v.err)))
		} else {
			m.picker.ApplyPathSearch(v.query, v.model, v.items, false)
			m.root.pickerNotice = v.notice
		}
		m.layout()
		return m, nil
	case createFolderResult:
		if !m.pickerCurrent(v.target, v.intent, v.gen) {
			return m, nil
		}
		m.requestCancel()
		m.requestCancel = nil
		if v.err == nil && v.path == "" {
			v.err = fmt.Errorf("%w; cancel and check the parent folder before retrying", filepicker.ErrFolderCreationUnknown)
		}
		if !m.picker.CompleteCreateFolderFor(v.intent, v.err) {
			return m, nil
		}
		m.layout()
		if v.err != nil {
			return m, nil
		}
		m.root.pickerNotice = "Created folder: " + v.name
		return m, m.browse(v.path, 0, false, v.intent)
	case inspectResult:
		if v.gen != m.gen || (v.target != nil && !m.pickerCurrent(v.target, v.intent, v.gen)) {
			return m, nil
		}
		m.requestCancel()
		m.requestCancel = nil
		if v.err != nil {
			m.root.pickerNotice = "Could not inspect folder: " + v.err.Error()
			m.root.notice = m.root.pickerNotice
			return m, nil
		}
		m.addIssues(v.snapshot.Issues...)
		if v.snapshot.PathError != "" {
			m.root.notice, m.root.pickerNotice = v.snapshot.PathError, v.snapshot.PathError
			return m, nil
		}
		if strings.TrimSpace(v.snapshot.Root) == "" {
			m.root.notice = "Folder inspection returned no project path"
			m.root.pickerNotice = m.root.notice
			return m, nil
		}
		m.result = v.snapshot.Root
		return m, m.quit()
	case tea.KeyPressMsg:
		if ui.IsModifiedEscape(v) {
			return m, nil
		}
		if v.String() == "ctrl+q" {
			return m, m.quit()
		}
		if m.root.mode == introduction && v.Code == tea.KeyEsc {
			return m, m.quit()
		}
		if m.root.mode == picking && !m.picker.CreatingFolder() && v.String() == "ctrl+o" {
			return m, m.picker.ConfirmSelection().Cmd
		}
		if m.root.mode == picking && !m.picker.CreatingFolder() && v.String() == "ctrl+l" {
			m.host.Focus(pathID)
			return m, nil
		}
		// The shared action bar owns its individual buttons and Tab/Shift+Tab
		// between them. Do not steal those keys at the page boundary.
		if v.Code == tea.KeyTab && !m.picker.CreatingFolder() && (m.root.mode != picking || m.host.Focused() != filepicker.ActionsID) {
			if m.root.mode == picking && m.picker.SearchTab(m.host.Focused(), v.Mod.Contains(tea.ModShift)) {
				return m, nil
			}
			m.cycleFocus(v.Mod.Contains(tea.ModShift))
			return m, nil
		}
		if m.root.mode == selection && v.Mod == 0 && (v.Code == tea.KeyUp || v.Code == tea.KeyDown) && m.moveChooserFocus(v.Code == tea.KeyUp) {
			return m, nil
		}
		if m.root.mode == selection && m.root.hasSearch() {
			switch focused := m.host.Focused(); {
			case focused == searchID && v.Code == tea.KeyEsc && m.root.search.Value() == "":
				m.focusFirstChoice()
				return m, nil
			case focused != searchID && strings.TrimSpace(v.Text) != "":
				m.host.Focus(searchID) // typing searches from anywhere on the page
			}
		}
	}
	previousFocus := m.host.Focused()
	r := m.host.Handle(msg)
	if key, ok := msg.(tea.KeyPressMsg); ok && key.Code == tea.KeyTab && m.root.mode == picking && !m.picker.CreatingFolder() && previousFocus == filepicker.ActionsID && m.host.Focused() != previousFocus {
		// The picker has finished traversing its own action buttons. Rejoin
		// this page's cycle so path controls and the issue reader stay reachable.
		if m.host.Focused() != filepicker.NewFolderID {
			m.host.Focus(previousFocus)
			m.cycleFocus(key.Mod.Contains(tea.ModShift))
		}
	}
	if r.Action != nil {
		switch r.Action.ID {
		case "startup.go":
			cmd := m.openPicker()
			ctx, cancel := context.WithTimeout(m.saveParent, requestTimeout)
			save := &introductionSave{ctx: ctx, cancel: cancel, done: make(chan struct{})}
			save.send = func() savedMsg {
				_, err := m.service.Save(ctx, []setting.Edit{{Path: []string{"onboarding", "introduction_completed"}, After: json.RawMessage("true")}})
				return savedMsg{err}
			}
			m.save = save
			return m, tea.Batch(cmd, func() tea.Msg { return save.await() })
		case "startup.open":
			return m, m.openPicker()
		case "startup.quit":
			return m, m.quit()
		case "startup.cancel":
			// Use the picker's own Esc ladder, including search clearing.
			m.picker.FocusFilter()
			return m, m.host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc}).Cmd
		case "startup.path":
			path := strings.TrimSpace(m.root.path.Value())
			if path == "" {
				m.root.pickerNotice = "Enter a folder path"
				return m, nil
			}
			if !filepath.IsAbs(path) {
				path = filepath.Join(m.picker.Current(), path)
			}
			return m, m.browse(filepath.Clean(path), 0, false, filepicker.IntentToken{Epoch: m.picker.OpenEpoch(), Sequence: m.picker.IntentSequence()})
		case "startup.more":
			if m.nextOffset >= 0 {
				return m, m.browse(m.pagePath, m.nextOffset, m.pageExpand, filepicker.IntentToken{Epoch: m.picker.OpenEpoch(), Sequence: m.picker.IntentSequence()})
			}
		case "startup.search":
			// Enter in the search opens the first match.
			for _, item := range m.root.previous.Items() {
				if item.Selectable() {
					return m, m.inspect(item.ID, nil, filepicker.IntentToken{})
				}
			}
			return m, nil
		case openWorkspaceAction:
			if item, ok := r.Action.Payload.(ui.ListItem); ok {
				return m, m.inspect(item.ID, nil, filepicker.IntentToken{})
			}
		case "window.close":
			m.leavePicker()
			return m, nil
		}
	}
	m.layout()
	return m, r.Cmd
}

// syncKeyboard applies the shared touch keyboard policy to this page: the
// path field asks for the keyboard only when the person taps into it.
func (m *Model) syncKeyboard(msg tea.Msg) {
	defer m.syncSearch()
	if m.closed || !m.viewer.Touch() {
		return
	}
	mode := termstream.KeyboardHidden
	if m.host.FocusAcceptsText() {
		mode = termstream.KeyboardText
	}
	release, tapped := msg.(tea.MouseReleaseMsg)
	if next, send := m.keyboard.Next(mode, tapped && release.Button == tea.MouseLeft, false); send {
		m.viewer.ShowKeyboard(next)
		m.host.SetCaretHidden(!m.keyboard.Typing())
	}
}

// syncSearch gives the page of a phone to the search while the person types in
// it, and gives it back when the search is empty again.
func (m *Model) syncSearch() {
	r := m.root
	searching := r.mode == selection && m.viewer.Touch() && r.hasSearch() && (m.host.Focused() == searchID && m.keyboard.Shown() || r.search.Value() != "")
	if searching != r.searching {
		r.searching = searching
		m.layout()
	}
}

// focusFirstChoice focuses what most people want: the workspace to continue,
// or New workspace when there is none.
func (m *Model) focusFirstChoice() {
	if m.root.hasLast() {
		m.host.Focus(continueID)
	} else {
		m.host.Focus(openID)
	}
}

func (m *Model) quit() tea.Cmd { m.closed = true; m.stopRequest(); m.cancel(); return tea.Quit }

// moveChooserFocus lets arrows traverse the vertical page without requiring a
// mouse or a Tab just to reach the list. Inside the list, the shared control
// keeps owning movement until the user reaches its first/last selectable row.
func (m *Model) moveChooserFocus(back bool) bool {
	focused := m.host.Focused()
	if focused == issuesID {
		return false // read-only issue text keeps its own scroll keys
	}
	if focused == previousID {
		items := m.root.previous.Items()
		step := 1
		if back {
			step = -1
		}
		for i := m.root.previous.SelectedIndex() + step; i >= 0 && i < len(items); i += step {
			if items[i].Selectable() {
				return false
			}
		}
	}
	m.cycleFocus(back)
	if m.host.Focused() == quitID && m.root.hasLast() {
		m.cycleFocus(back) // it stands beside New workspace, not below it
	}
	if m.host.Focused() == previousID {
		key := tea.KeyHome
		if back {
			key = tea.KeyEnd
		}
		m.host.Handle(tea.KeyPressMsg{Code: key})
	}
	return true
}

func (m *Model) cycleFocus(back bool) {
	ids := []ui.ComponentID{goID}
	switch m.root.mode {
	case selection:
		ids = []ui.ComponentID{continueID, openID, quitID, searchID, previousID}
	case picking:
		ids = []ui.ComponentID{pathID, pathGoID, moreID, filepicker.DrivesID, filepicker.FilterID, filepicker.NewFolderID, filepicker.ListID, filepicker.ActionsID}
	}
	if len(m.issues) > 0 {
		ids = append(ids, issuesID)
	}
	// An empty list and disabled More folders are not keyboard destinations.
	available := ids[:0]
	for _, id := range ids {
		component := m.host.Component(id)
		bounds, mounted := m.host.ScreenRect(id)
		if component == nil || !mounted || bounds.Empty() || component.Semantics().Disabled {
			continue
		}
		if id == previousID {
			if item, ok := m.root.previous.Selected(); !ok || !item.Selectable() {
				continue
			}
		}
		available = append(available, id)
	}
	ids = available
	if len(ids) == 0 {
		return
	}
	idx := -1
	for i, id := range ids {
		if id == m.host.Focused() {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = 0
		if back {
			idx = len(ids) - 1
		}
	} else if back {
		idx = (idx + len(ids) - 1) % len(ids)
	} else {
		idx = (idx + 1) % len(ids)
	}
	if bar, ok := m.host.Component(ids[idx]).(*ui.ActionBar); ok {
		if back {
			bar.FocusLast()
		} else {
			bar.FocusFirst()
		}
	}
	m.host.Focus(ids[idx])
}
func (m *Model) openPicker() tea.Cmd {
	m.root.mode = picking
	m.root.pickerNotice = ""
	m.retained = 0
	m.pageEntries = nil
	m.nextOffset = -1
	m.root.more.SetDisabled(true)
	root := m.browseRoot
	if root == "" {
		root = string(filepath.Separator)
	}
	m.picker.Open(root, filepicker.ModeFolder, nil)
	m.root.path.SetValue(root)
	m.layout()
	m.picker.FocusFilter()
	return m.browse(root, 0, false, filepicker.IntentToken{Epoch: m.picker.OpenEpoch(), Sequence: m.picker.IntentSequence()})
}
func (m *Model) leavePicker() {
	m.menu = nil
	m.stopRequest()
	m.picker.Close()
	m.root.mode = selection
	m.root.pickerNotice = ""
	m.layout()
	m.focusFirstChoice()
}
func (m *Model) browse(path string, offset int, expand bool, intent filepicker.IntentToken) tea.Cmd {
	ctx, gen := m.request()
	var ok bool
	if expand {
		ok = m.picker.BeginAsyncDirectoryExpandFor(path, intent)
	} else {
		ok = m.picker.BeginAsyncDirectoryLoadFor(path, intent)
	}
	if !ok {
		return nil
	}
	m.root.more.SetDisabled(true)
	target := m.picker
	return m.owner.command(ctx, func(ctx context.Context) tea.Msg {
		page, err := m.service.Browse(ctx, coreprotocol.StartupBrowseRequest{Path: path, Offset: offset})
		return browseResult{target: target, intent: intent, gen: gen, path: path, offset: offset, expand: expand, page: page, err: err}
	})
}

func (m *Model) createFolder(v filepicker.CreateFolderMsg) tea.Cmd {
	ctx, gen := m.request()
	m.root.more.SetDisabled(true)
	return m.owner.command(ctx, func(ctx context.Context) tea.Msg {
		path, err := m.service.CreateWorkspaceFolder(ctx, v.Parent, v.Name)
		var uncertain *coreclient.UncertainError
		if err != nil && (ctx.Err() != nil || errors.As(err, &uncertain) || errors.Is(err, projectpath.ErrParentMovedAfterCreate)) {
			err = fmt.Errorf("%w; cancel and check the parent folder before retrying: %v", filepicker.ErrFolderCreationUnknown, err)
		}
		return createFolderResult{target: v.Target, intent: v.Intent(), gen: gen, path: path, name: v.Name, err: err}
	})
}
func (m *Model) search(v filepicker.SearchMsg) tea.Cmd {
	m.stopRequest()
	if strings.TrimSpace(v.Query) == "" {
		m.picker.CancelAsyncDirectoryLoad()
		m.picker.ClearPathSearch()
		m.root.pickerNotice = ""
		m.root.more.SetDisabled(m.nextOffset < 0)
		return nil
	}
	m.picker.BeginPathSearch(v.Query)
	m.root.more.SetDisabled(true)
	root := m.picker.Current()
	hidden := m.picker.ShowHidden()
	ctx, gen := m.request()
	return m.owner.command(ctx, func(ctx context.Context) tea.Msg {
		cat, err := m.service.Catalog(ctx, root, hidden)
		var model *filetree.Model
		var items []ui.TreeItem
		if err == nil {
			model = filetree.NewSearchModel(root, filetree.ModelOptions{DirectoriesOnly: true}, filetree.RankPathEntries(cat.Entries, v.Query))
			model.SetShowHidden(hidden)
			items = filetree.TreeItems(model)
		}
		notice := ""
		if cat.Truncated {
			notice = "The search stopped at its work limit. Open a more specific folder to continue."
		}
		if cat.Errors > 0 {
			notice = fmt.Sprintf("Search skipped %d unreadable folders. %s", cat.Errors, notice)
		}
		return searchResult{target: v.Target, intent: v.Intent(), gen: gen, query: v.Query, model: model, items: items, notice: notice, err: err}
	})
}
func (m *Model) inspect(path string, target *filepicker.Screen, intent filepicker.IntentToken) tea.Cmd {
	ctx, gen := m.request()
	m.root.pickerNotice, m.root.notice = checkingFolder, checkingFolder
	return m.owner.command(ctx, func(ctx context.Context) tea.Msg {
		snapshot, err := m.service.Inspect(ctx, path)
		return inspectResult{gen: gen, target: target, intent: intent, snapshot: snapshot, err: err}
	})
}
