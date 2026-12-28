package viewmodel

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/text/textencoding"
	"crude/tui/screens/findinfiles"
	"crude/tui/screens/gitdiff"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/usertext"
	"crude/workspace/fileio"
	"crude/workspace/fileops"
	"crude/workspace/gitrepo"
	"crude/workspace/localhistory"
)

const projectReplaceOverlay ui.OverlayID = "project-replace-review"

type projectReplaceReview struct {
	ui.Base
	review     *gitdiff.Review
	bar        *ui.ActionBar
	owner      shellport.Workspace
	screen     *findinfiles.Screen
	generation uint64
	request    findinfiles.ReplaceMsg
	edits      []fileio.ProjectFileReplacement
	skipped    int
	busy       bool
	cancel     context.CancelFunc
	done       chan struct{}
	start      tea.Cmd
}
type projectReplaceActionMsg struct {
	review *projectReplaceReview
	action string
}
type clientProjectReplaceMsg struct {
	generation uint64
	screen     *findinfiles.Screen
	port       shellport.Workspace
	request    findinfiles.ReplaceMsg
	edits      []fileio.ProjectFileReplacement
	skipped    int
	err        error
	summary    string
	files      []gitdiff.File
}
type projectReplaceAppliedMsg struct {
	review *projectReplaceReview
	result fileops.ResultMsg
	safety string
}

func (p *projectReplaceReview) Children() []ui.Component { return []ui.Component{p.review, p.bar} }
func (p *projectReplaceReview) Measure(_ ui.LayoutContext, c ui.Constraints) ui.Size {
	return c.ClampSize(ui.Size{W: c.MaxW, H: c.MaxH})
}
func (p *projectReplaceReview) Layout(ctx ui.LayoutContext, r ui.Rect) {
	p.SetBounds(r)
	p.review.Layout(ctx, ui.Rect{W: r.W, H: max(0, r.H-2)})
	p.bar.Layout(ctx, ui.Rect{Y: max(0, r.H-1), W: r.W, H: min(1, r.H)})
}
func (p *projectReplaceReview) Paint(*surface.CellBuffer, int, int, ui.PaintContext) {}
func (p *projectReplaceReview) SetTokens(t *ui.TokenSet)                             { p.review.SetTokens(t); p.bar.SetTokens(t) }
func (p *projectReplaceReview) Handle(ctx ui.EventContext, e ui.Event) ui.EventResult {
	if e.IsKey() && e.Key.Code == tea.KeyEsc {
		return p.HandleAction(ctx, ui.Action{ID: "cancel"})
	}
	if e.IsKey() {
		switch e.Key.Code {
		case tea.KeyPgUp, tea.KeyPgDown, tea.KeyUp, tea.KeyDown, tea.KeyHome, tea.KeyEnd:
			return p.review.Scroll(ctx, e)
		case tea.KeyTab:
			return reviewFocus(p.bar.ID()) // the change gives the focus back
		}
	}
	return ui.EventResult{}
}

// ComparisonDocuments is the change that the dialog asks about.
func (p *projectReplaceReview) ComparisonDocuments() []*gitdiff.Document {
	return []*gitdiff.Document{p.review.Changes()}
}
func (p *projectReplaceReview) HandleAction(_ ui.EventContext, a ui.Action) ui.EventResult {
	if p.busy {
		return ui.EventResult{Handled: true}
	}
	if a.ID == "actionbar.exit.forward" || a.ID == "actionbar.exit.backward" {
		return reviewFocus(p.review.FocusID())
	}
	if a.ID != "apply" && a.ID != "cancel" {
		return ui.EventResult{}
	}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return projectReplaceActionMsg{p, a.ID} }}
}

func (m *App) applyProjectReplace(request findinfiles.ReplaceMsg) tea.Cmd {
	s := m.find.inFiles
	if s == nil || s != request.Screen || s.Replacing() || request.Generation != s.Generation() || request.Query != s.Query() || request.Replacement != s.Replacement() || request.Options != s.Options() {
		return nil
	}
	matches := append([]fileio.ProjectSearchMatch(nil), s.Results()...)
	if len(request.Matches) > 0 {
		matches = request.Matches
	} else if !request.All {
		matches = []fileio.ProjectSearchMatch{request.Match}
	}
	// Capture immutable values on Update; all reads/planning run in the command.
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	local := make(map[string]string)
	if m.EditorState != nil {
		for path, tab := range m.EditorState.Tabs {
			if tab != nil && tab.Editor != nil {
				local[filepath.Clean(path)] = tab.Editor.Value()
			}
		}
	}
	ctx, _ := m.lspRequestContext()
	s.SetReplacing(true)
	m.markProjectSearchDirty()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		var edits []fileio.ProjectFileReplacement
		var skipped int
		var err error
		if planner, ok := owner.(interface {
			PlanProjectReplace(context.Context, []fileio.ProjectSearchMatch, string, string, fileio.ProjectSearchOptions) ([]fileio.ProjectFileReplacement, int, error)
		}); ok {
			edits, skipped, err = planner.PlanProjectReplace(ctx, matches, request.Query, request.Replacement, request.Options)
		} else {
			edits, skipped, err = fileio.PlanProjectReplaceWithReader(matches, request.Query, request.Replacement, request.Options, func(path string) ([]byte, error) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if text, ok := local[filepath.Clean(path)]; ok {
					return []byte(text), nil
				}
				return readProjectReplaceLocalFile(path)
			})
		}
		var files []gitdiff.File
		if err == nil {
			files, err = projectReplacementFiles(ctx, edits)
		}
		return clientProjectReplaceMsg{generation: generation, screen: s, port: owner, request: request, edits: edits, skipped: skipped, err: err, summary: projectReplacementSummary(edits, skipped), files: files}
	}
}

// Standalone/test replacement preparation only. Connected replacement planning
// already belongs to the core; language-edit reviews never use this reader.
func readProjectReplaceLocalFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 2<<20 {
		return nil, fmt.Errorf("replacement requires a regular file up to 2 MiB: %s", path)
	}
	f, err := fileio.OpenReadSharedDelete(path)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(f, (2<<20)+1))
	closeErr := f.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if len(data) > 2<<20 {
		return nil, fmt.Errorf("replacement source grew beyond 2 MiB")
	}
	return data, nil
}

func (m *App) applyClientProjectReplace(msg clientProjectReplaceMsg) tea.Cmd {
	if msg.generation != m.workspaces.switchGen.Load() || msg.port != m.ws || msg.screen != m.find.inFiles {
		return nil
	}
	s := msg.screen
	s.SetReplacing(false)
	if msg.request.Generation != s.Generation() || msg.request.Query != s.Query() || msg.request.Replacement != s.Replacement() || msg.request.Options != s.Options() {
		m.markProjectSearchDirty()
		return nil
	}
	if msg.err != nil {
		s.SetNotice(usertext.Failure("Could not prepare replacements", msg.err))
		m.Feedback.NotifyFailure("Could not prepare replacements", msg.err)
		m.markProjectSearchDirty()
		return nil
	}
	if len(msg.edits) == 0 {
		s.SetNotice("No exact matches to replace.")
		m.markProjectSearchDirty()
		return nil
	}
	if err := m.validateProjectReplacement(msg.edits); err != nil {
		s.SetNotice(usertext.Reason(err))
		m.markProjectSearchDirty()
		return nil
	}
	p := &projectReplaceReview{Base: ui.NewBase("project-replace/body"), owner: msg.port, screen: s, generation: msg.generation, request: msg.request, edits: msg.edits, skipped: msg.skipped}
	tokens := ui.NewTokenSet(m.Theme)
	p.review = gitdiff.NewReview("project-replace/detail", tokens)
	p.review.Set(msg.summary, msg.files)
	p.bar = ui.NewActionBar("project-replace/actions", tokens, ui.ActionBarButton{Label: "Apply replacements", Action: "apply", Enabled: true, Variant: ui.VariantPrimary}, ui.ActionBarButton{Label: "Cancel", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
	p.bar.SetCancelAction("cancel")
	p.bar.FocusLast()
	w, h := min(100, max(1, m.width-4)), min(28, max(1, m.height-4))
	frame := ui.NewWindowFrameWidget(m.Theme, "project-replace/frame", ui.FrameDialog, "Review replacements", p, nil, false, w, h)
	frame.Focus(p.bar.ID())
	fw := wm.NewFloatingWindow(string(projectReplaceOverlay), "", frame, w, h, wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true), wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(false), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(fw, m.width, m.height)
	m.find.replaceReview = p
	m.overlayHost.Open(projectReplaceOverlay, fw, ui.ModalDialogPolicy(), func() {
		if p.cancel != nil {
			p.cancel()
		}
		if m.find.replaceReview == p {
			m.find.replaceReview = nil
		}
	})
	return nil
}

func projectReplacementSummary(edits []fileio.ProjectFileReplacement, skipped int) string {
	count := 0
	for _, edit := range edits {
		count += edit.Count
	}
	text := fmt.Sprintf("%s in %s.", gitCountNoun(count, "replacement"), gitCountNoun(len(edits), "file"))
	if skipped > 0 {
		text += fmt.Sprintf(" %s changed after the search and will not change.", gitCountNoun(skipped, "match"))
	}
	return text + "\nCrude saves a Local History copy before it changes files."
}

// projectReplacementFiles prepares the changes for the review off Update.
func projectReplacementFiles(ctx context.Context, edits []fileio.ProjectFileReplacement) ([]gitdiff.File, error) {
	comparisons := make([]gitrepo.Comparison, 0, len(edits))
	for _, edit := range edits {
		comparisons = append(comparisons, gitrepo.Comparison{Path: filepath.ToSlash(edit.RelativePath), AbsolutePath: edit.Path,
			Before: []byte(edit.OldContent), After: []byte(edit.NewContent), BeforePresent: true, AfterPresent: true, Historical: true})
	}
	return gitdiff.PrepareComparisonsContext(ctx, comparisons)
}

func (m *App) validateProjectReplacement(edits []fileio.ProjectFileReplacement) error {
	for _, edit := range edits {
		if m.EditorState != nil {
			if tab := m.EditorState.Tabs[filepath.Clean(edit.Path)]; tab != nil && tab.Editor != nil {
				ed := tab.Editor
				state := ed.DocumentState()
				before, _, err := textencoding.DecodeText([]byte(edit.OldContent))
				if err != nil || ed.Modified() || ed.Value() != string(before) || state.PendingEdits > 0 || state.InFlight || state.UndoPending || state.Conflict != nil {
					return usertext.InputError(fmt.Sprintf("Save or close %s, then search again.", edit.RelativePath))
				}
			}
		}
	}
	return nil
}

func (m *App) handleProjectReplaceAction(msg projectReplaceActionMsg) tea.Cmd {
	p := msg.review
	if p == nil || m.find.replaceReview != p || p.busy || p.owner != m.ws || p.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	if msg.action == "cancel" {
		m.overlayHost.Close(projectReplaceOverlay)
		return nil
	}
	if msg.action != "apply" {
		return nil
	}
	if p.screen != m.find.inFiles || p.request.Generation != p.screen.Generation() || p.request.Query != p.screen.Query() || p.request.Replacement != p.screen.Replacement() || p.request.Options != p.screen.Options() {
		m.overlayHost.Close(projectReplaceOverlay)
		return nil
	}
	if err := m.validateProjectReplacement(p.edits); err != nil {
		p.review.Set("No files changed.\n"+usertext.Reason(err), nil)
		m.forceFrame()
		return nil
	}
	p.busy = true
	p.bar.SetButtons(ui.ActionBarButton{Label: "Applying…", Action: "apply", Enabled: false})
	if fw := m.overlayHost.Window(projectReplaceOverlay); fw != nil {
		fw.MarkContentDirty()
	}
	ctx, _ := m.lspRequestContext()
	ctx, p.cancel = context.WithCancel(ctx)
	p.done = make(chan struct{})
	var once sync.Once
	var output projectReplaceAppliedMsg
	done, owner, edits := p.done, p.owner, p.edits
	p.start = func() tea.Msg {
		once.Do(func() {
			defer close(done)
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			result, safety := applyReviewedProjectReplacement(ctx, owner, edits)
			output = projectReplaceAppliedMsg{p, result, safety}
		})
		return output
	}
	return p.start
}

func applyReviewedProjectReplacement(ctx context.Context, owner shellport.Workspace, edits []fileio.ProjectFileReplacement) (fileops.ResultMsg, string) {
	fail := func(err error) (fileops.ResultMsg, string) {
		return fileops.ResultMsg{Op: fileops.OpApplyEdit, Err: err}, ""
	}
	history := owner.LocalHistory()
	if history == nil {
		return fail(fmt.Errorf("local history is required for recoverable project replacement"))
	}
	paths := make([]string, 0, len(edits))
	disk := make([]fileops.Edit, 0, len(edits))
	for _, edit := range edits {
		rel, err := filepath.Rel(owner.RootPath(), edit.Path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fail(fmt.Errorf("replacement path is outside the workspace"))
		}
		paths = append(paths, filepath.ToSlash(rel))
		disk = append(disk, fileops.Edit{Path: edit.Path, OldContent: edit.OldContent, NewContent: edit.NewContent})
	}
	snapshot, _, err := history.SnapshotIfChanged(ctx, localhistory.SnapshotOptions{Kind: "safety", Label: "Before project replacement", IncludePaths: paths, DisableGitIgnore: true})
	if err != nil {
		return fail(err)
	}
	for i, edit := range edits {
		entry, ok := snapshot.Entries[paths[i]]
		if !ok || entry.Type != localhistory.EntryFile || entry.Hash != fmt.Sprintf("%x", sha256.Sum256([]byte(edit.OldContent))) {
			return fail(fmt.Errorf("%s changed before its safety snapshot; no files changed", edit.RelativePath))
		}
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	return owner.ApplyWorkspaceEdit(disk), snapshot.ID
}

func (m *App) handleProjectReplaceApplied(msg projectReplaceAppliedMsg) tea.Cmd {
	p := msg.review
	if p == nil || p.owner != m.ws || p.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	if m.find.replaceReview != p {
		return nil
	}
	p.busy = false
	if msg.result.Err != nil {
		p.review.Set("Crude could not finish replacing text. Check the files and Local History before you try again.", nil)
		m.Feedback.NotifyErrorDetail("Could not finish replacing text", msg.result.Err.Error()+"\nLocal History: "+msg.safety)
		p.bar.SetButtons(ui.ActionBarButton{Label: "Close", Action: "cancel", Enabled: true, Variant: ui.VariantSecondary})
		if fw := m.overlayHost.Window(projectReplaceOverlay); fw != nil {
			fw.MarkContentDirty()
		}
		return nil
	}
	for _, edit := range p.edits {
		if m.EditorState != nil {
			if tab := m.EditorState.Tabs[filepath.Clean(edit.Path)]; tab != nil {
				tab.Editor.SignalDiskChanged()
			}
		}
	}
	m.overlayHost.Close(projectReplaceOverlay)
	if p.screen != m.find.inFiles {
		return nil
	}
	cmd := p.screen.ScheduleSearch()
	p.screen.SetNotice(fmt.Sprintf("Replaced text in %d files. Undo in Local History.", len(p.edits)))
	m.markProjectSearchDirty()
	return cmd
}
