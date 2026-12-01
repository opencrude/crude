package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/workspace"
	"crude/workspace/fileio"
)

const (
	gitHostingPageSize                   = 20
	gitHostingDetailOverlay ui.OverlayID = "git-hosting-review"
)

type gitHostingState struct {
	sequence uint64
	owner    gitHostingOwner
	menu     *ui.ContextMenuState
	cancel   context.CancelFunc
	detail   *gitHostingDetail
	link     *webLinkPrompt
}

type gitHostingOwner struct {
	workspace    uint64
	root, source string
}

type gitHostingLoadedMsg struct {
	sequence uint64
	apply    func(*App, error)
	err      error
}

func (m *App) currentGitHostingOwner() gitHostingOwner {
	if m.gitPanel == nil {
		return gitHostingOwner{}
	}
	snapshot := m.gitPanel.Snapshot()
	return gitHostingOwner{m.workspaceSwitchGen.Load(), snapshot.RepositoryRoot, snapshot.SourceID}
}

func (m *App) gitHostingCurrent(sequence uint64) bool {
	s := &m.gitHosting
	return s.sequence == sequence && s.owner.root != "" && s.owner == m.currentGitHostingOwner() && m.gitPanelOpen()
}

func (m *App) resetGitHosting() {
	s := m.gitHosting
	m.gitHosting = gitHostingState{sequence: s.sequence + 1}
	if s.cancel != nil {
		s.cancel()
	}
	if m.overlayHost == nil {
		return
	}
	if s.menu != nil && m.LastContextMenu == s.menu {
		m.closeContextMenu()
	}
	if s.link != nil && m.webLink == s.link {
		m.overlayHost.Close(webLinkOverlay)
	}
	if s.detail != nil {
		m.overlayHost.Close(gitHostingDetailOverlay)
	}
}

func (m *App) openGitHosting() tea.Cmd {
	m.resetGitHosting()
	if m.overlayHost == nil || !m.gitPanelOpen() {
		return nil
	}
	m.gitHosting.owner = m.currentGitHostingOwner()
	service := m.gitPanelService()
	hosting, capable := service.(shellport.GitHosting)
	remotes, canList := service.(shellport.GitRemoteSelection)
	if !capable || !canList || m.gitHosting.owner.root == "" {
		return m.gitHostingMenu("Browse Reviews", "", nil, []ui.ContextMenuItem{{Label: "Reviews are unavailable for this repository.", Disabled: true}})
	}
	return runGitHostingRead(m, "Browse Reviews", "Reading Git remotes…", func(ctx context.Context) ([]workspace.GitRemote, error) {
		list, err := remotes.Remotes(ctx)
		if err != nil {
			// Git diagnostics can include raw remote URLs. Only show recovery guidance.
			return nil, errors.New("Could not read the Git remotes. Check the repository's remote settings and try again.")
		}
		return list, nil
	}, func(m *App, remotes []workspace.GitRemote) {
		if len(remotes) == 0 {
			m.gitHostingMenu("Browse Reviews", "", nil, []ui.ContextMenuItem{{Label: "Add a Git remote to browse reviews.", Disabled: true}})
			return
		}
		seq := m.gitHosting.sequence
		selectProvider := func(provider workspace.GitHostingProvider) {
			if m.gitHostingCurrent(seq) {
				m.chooseGitHostingRemote(hosting, provider, remotes)
			}
		}
		m.gitHostingMenu("Choose a Provider", "", nil, []ui.ContextMenuItem{
			{Label: "GitHub", Detail: "Pull requests", Action: func() { selectProvider(workspace.GitHostingGitHub) }},
			{Label: "GitLab", Detail: "Merge requests", Action: func() { selectProvider(workspace.GitHostingGitLab) }},
		})
	})
}

func (m *App) chooseGitHostingRemote(hosting shellport.GitHosting, provider workspace.GitHostingProvider, remotes []workspace.GitRemote) {
	m.gitHosting.sequence++
	seq := m.gitHosting.sequence
	items := make([]ui.ContextMenuItem, 0, len(remotes))
	for _, remote := range remotes {
		// Show only the name; raw remote URLs can contain credentials.
		items = append(items, ui.ContextMenuItem{Label: gitHostingLiteral(remote.Name, false), Action: func() {
			if !m.gitHostingCurrent(seq) {
				return
			}
			m.runDetachedAsyncCmd(runGitHostingRead(m, "Choose a Remote", "Reading the fetch URL…", func(ctx context.Context) (workspace.GitHostingTarget, error) {
				return hosting.HostingTarget(ctx, remote.Name, provider)
			}, func(m *App, target workspace.GitHostingTarget) {
				if target.Remote != remote.Name || target.Provider != provider || target.Host == "" || target.Project == "" {
					m.gitHostingError("Choose a Remote", "Could not identify the selected project.")
					return
				}
				seq := m.gitHosting.sequence
				m.gitHostingMenu(gitHostingReviewLabel(provider), gitHostingProjectLabel(target), nil, []ui.ContextMenuItem{
					{Label: "Load open reviews", Action: func() {
						if m.gitHostingCurrent(seq) {
							m.runDetachedAsyncCmd(m.readGitHostingPage(hosting, target, 1))
						}
					}},
				})
			}))
		}})
	}
	m.gitHostingMenu("Choose a Remote", gitHostingReviewLabel(provider), nil, items)
}

func (m *App) readGitHostingPage(service shellport.GitHosting, target workspace.GitHostingTarget, page int) tea.Cmd {
	title := gitHostingReviewLabel(target.Provider)
	return runGitHostingRead(m, title, "Loading open reviews…", func(ctx context.Context) ([]workspace.GitHostingReview, error) {
		return service.ListHostingReviews(ctx, workspace.GitHostingListRequest{Target: target, Limit: gitHostingPageSize, Page: page})
	}, func(m *App, reviews []workspace.GitHostingReview) {
		m.showGitHostingPage(service, target, page, reviews)
	})
}

func (m *App) showGitHostingPage(service shellport.GitHosting, target workspace.GitHostingTarget, page int, reviews []workspace.GitHostingReview) {
	m.gitHosting.sequence++
	seq := m.gitHosting.sequence
	title := gitHostingReviewLabel(target.Provider)
	var navigation, items []ui.ContextMenuItem
	turnPage := func(page int) func() {
		return func() {
			if m.gitHostingCurrent(seq) {
				m.runDetachedAsyncCmd(m.readGitHostingPage(service, target, page))
			}
		}
	}
	if page > 1 {
		navigation = append(navigation, ui.ContextMenuItem{Label: "Previous page", Action: turnPage(page - 1)})
	}
	if len(reviews) == gitHostingPageSize {
		navigation = append(navigation, ui.ContextMenuItem{Label: "Next page", Action: turnPage(page + 1)})
	}
	for _, review := range reviews {
		label := gitHostingReviewNumber(target.Provider, review.Number) + " " + gitHostingLiteral(review.Title, false)
		if review.Draft {
			label = gitHostingReviewNumber(target.Provider, review.Number) + " [Draft] " + gitHostingLiteral(review.Title, false)
		}
		items = append(items, ui.ContextMenuItem{Label: label, Action: func() {
			if m.gitHostingCurrent(seq) {
				m.runDetachedAsyncCmd(runGitHostingRead(m, title, "Loading review…", func(ctx context.Context) (workspace.GitHostingReview, error) {
					return service.ViewHostingReview(ctx, workspace.GitHostingViewRequest{Target: target, Number: review.Number})
				}, func(m *App, detail workspace.GitHostingReview) {
					if detail.Number != review.Number {
						m.gitHostingError(title, "Could not read the selected review.")
						return
					}
					m.showGitHostingDetail(target, detail, func() { m.showGitHostingPage(service, target, page, reviews) })
				}))
			}
		}})
	}
	if len(reviews) == 0 {
		label := "No open reviews."
		if page > 1 {
			label = "No more open reviews."
		}
		items = append(items, ui.ContextMenuItem{Label: label, Disabled: true})
	}
	section := fmt.Sprintf("%s · Page %d", gitHostingProjectLabel(target), page)
	m.gitHostingMenu(title, section, navigation, items)
}

func runGitHostingRead[T any](m *App, title, loading string, read func(context.Context) (T, error), show func(*App, T)) tea.Cmd {
	if m.gitHosting.cancel != nil {
		m.gitHosting.cancel()
	}
	m.gitHosting.sequence++
	seq := m.gitHosting.sequence
	parent, cancel := context.WithCancel(context.Background())
	m.gitHosting.cancel = cancel
	m.gitHostingMenu(title, "", nil, []ui.ContextMenuItem{{Label: loading, Disabled: true}})
	// Only the pending menu owns cancellation. Dismissing or replacing it
	// must not let a late request open a new menu on top of unrelated work.
	if entry := m.overlayHost.Get(ui.OverlayContextMenu); entry != nil {
		closeMenu := entry.OnClose
		entry.OnClose = func() {
			if closeMenu != nil {
				closeMenu()
			}
			cancel()
			if m.gitHosting.sequence == seq {
				m.gitHosting.cancel = nil
				m.gitHosting.menu = nil
			}
		}
	}
	return m.clientIOCommand(parent, func(ctx context.Context) tea.Msg {
		defer cancel()
		ctx, cancelDeadline := context.WithTimeout(ctx, 40*time.Second)
		defer cancelDeadline()
		value, err := read(ctx)
		return gitHostingLoadedMsg{sequence: seq, err: err, apply: func(m *App, err error) {
			if err != nil {
				m.gitHostingError(title, gitHostingLiteral(err.Error(), false))
				return
			}
			show(m, value)
		}}
	})
}

func (m *App) handleGitHostingLoaded(msg gitHostingLoadedMsg) tea.Cmd {
	if !m.gitHostingCurrent(msg.sequence) || m.gitHosting.cancel == nil || m.LastContextMenu != m.gitHosting.menu {
		return nil
	}
	if top := m.overlayHost.Top(); top == nil || top.ID != ui.OverlayContextMenu {
		m.resetGitHosting()
		return nil
	}
	m.closeContextMenu()
	msg.apply(m, msg.err)
	return nil
}

func (m *App) gitHostingError(title, detail string) {
	if m.Feedback != nil {
		m.Feedback.NotifyError(detail)
	}
	seq := m.gitHosting.sequence
	m.gitHostingMenu(title, "", nil, []ui.ContextMenuItem{{Label: "Could not load reviews.", Disabled: true},
		{Label: "Choose a provider and remote again", Action: func() {
			if m.gitHostingCurrent(seq) {
				m.runDetachedAsyncCmd(m.openGitHosting())
			}
		}}})
}

func (m *App) gitHostingMenu(title, section string, navigation, items []ui.ContextMenuItem) tea.Cmd {
	sections := []ui.ContextMenuSection{{Items: append([]ui.ContextMenuItem{{Label: "Close"}}, navigation...)}, {SectionLabel: section, Items: items}}
	menu := &ui.ContextMenuState{Title: title, Sections: sections}
	cmd := m.openContextMenuState(tea.Mouse{X: max(0, m.width/2-26), Y: m.shellTopRow() + 2}, menu)
	m.gitHosting.menu = menu
	return cmd
}

func gitHostingReviewLabel(provider workspace.GitHostingProvider) string {
	if provider == workspace.GitHostingGitLab {
		return "GitLab Merge Requests"
	}
	return "GitHub Pull Requests"
}

func gitHostingProjectLabel(target workspace.GitHostingTarget) string {
	return gitHostingLiteral(target.Host+"/"+target.Project, false)
}

func gitHostingReviewNumber(provider workspace.GitHostingProvider, number int) string {
	if provider == workspace.GitHostingGitLab {
		return "!" + strconv.Itoa(number)
	}
	return "#" + strconv.Itoa(number)
}

func gitHostingLiteral(text string, multiline bool) string {
	text = strings.ToValidUTF8(ansi.Strip(text), "�")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.Map(func(r rune) rune {
		if multiline && (r == '\n' || r == '\t') {
			return r
		}
		if unicode.IsSpace(r) && !multiline {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, text)
	if !multiline {
		return strings.TrimSpace(text)
	}
	return text
}

type gitHostingDetail struct {
	*ui.Flex
	link string
	back func()
}

type gitHostingDetailActionMsg struct {
	detail *gitHostingDetail
	action string
}

func (d *gitHostingDetail) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	if event.IsKey() && event.Key.Code == tea.KeyEsc {
		return d.HandleAction(ctx, ui.Action{ID: "back"})
	}
	return ui.EventResult{}
}

func (d *gitHostingDetail) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	if action.ID != "back" && action.ID != "link" {
		return ui.EventResult{}
	}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg {
		return gitHostingDetailActionMsg{detail: d, action: action.ID}
	}}
}

func (m *App) showGitHostingDetail(target workspace.GitHostingTarget, review workspace.GitHostingReview, back func()) {
	tokens := ui.NewTokenSet(m.Theme)
	reader := ui.NewTextReader("git-hosting/reader", tokens)
	number := gitHostingReviewNumber(target.Provider, review.Number)
	reader.TextArea().SetValue(gitHostingDetailText(target, review))
	reader.TextArea().SetCursorFlat(0)
	link := gitHostingReviewLink(target, review)
	buttons := []ui.ActionBarButton{
		{Label: "Open link…", Action: "link", Enabled: link != "", Variant: ui.VariantSecondary},
		{Label: "Back", Action: "back", Enabled: true, Variant: ui.VariantPrimary},
	}
	actions := ui.NewActionBar("git-hosting/actions", tokens, buttons...)
	actions.FocusLast()
	d := &gitHostingDetail{link: link, back: back, Flex: ui.NewFlex("git-hosting/detail", ui.FlexColumn, 1,
		ui.NewFlexChild(reader, 1, 1, 0), ui.NewFlexChild(actions, 0, 0, 1))}
	m.gitHosting.detail = d
	w, h := min(82, max(1, m.width-2)), min(26, max(1, m.height-2))
	frame := ui.NewWindowFrameWidget(m.Theme, "git-hosting/frame", ui.FrameDialog, gitHostingReviewLabel(target.Provider)+" "+number, d, nil, false, w, h)
	frame.Focus(reader.TextArea().ID())
	window := wm.NewFloatingWindow(string(gitHostingDetailOverlay), "", frame, w, h,
		wm.WithDecoration(true), wm.WithMovable(true), wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(false))
	wm.CenterOnScreen(window, m.width, m.height)
	policy := ui.ModalDialogPolicy()
	policy.Decorated, policy.Movable = true, true
	m.overlayHost.Open(gitHostingDetailOverlay, window, policy, func() {
		if m.gitHosting.detail == d {
			m.gitHosting.detail = nil
		}
	})
}

func (m *App) handleGitHostingDetailAction(msg gitHostingDetailActionMsg) tea.Cmd {
	d := m.gitHosting.detail
	if d == nil || d != msg.detail || !m.gitHostingCurrent(m.gitHosting.sequence) || m.overlayHost.Top() == nil || m.overlayHost.Top().ID != gitHostingDetailOverlay {
		return nil
	}
	switch msg.action {
	case "link":
		if d.link != "" {
			cmd := m.openWebLink(d.link)
			m.gitHosting.link = m.webLink
			return cmd
		}
	case "back":
		m.overlayHost.Close(gitHostingDetailOverlay)
		d.back()
	}
	return nil
}

func gitHostingDetailText(target workspace.GitHostingTarget, review workspace.GitHostingReview) string {
	var b strings.Builder
	b.WriteString(gitHostingLiteral(review.Title, false))
	b.WriteString("\n" + gitHostingProjectLabel(target))
	state := map[string]string{"open": "Open", "closed": "Closed", "merged": "Merged", "locked": "Locked"}[review.State]
	if review.Draft {
		state = "Draft · " + state
	}
	if state != "" {
		b.WriteString("\n" + state)
	}
	if author := gitHostingLiteral(review.Author, false); author != "" {
		b.WriteString("\nAuthor: " + author)
	}
	if review.Head != "" && review.Base != "" {
		b.WriteString("\n" + gitHostingLiteral(review.Head, false) + " → " + gitHostingLiteral(review.Base, false))
	}
	if !review.UpdatedAt.IsZero() {
		b.WriteString("\nUpdated: " + review.UpdatedAt.Format(time.DateOnly))
	}
	body := gitHostingLiteral(review.Body, true)
	if strings.TrimSpace(body) == "" {
		body = "No description."
	}
	b.WriteString("\n\n" + body)
	return b.String()
}

func gitHostingReviewLink(target workspace.GitHostingTarget, review workspace.GitHostingReview) string {
	u, err := fileio.WebURL(review.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host != target.Host || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" ||
		!utf8.ValidString(review.URL) || review.URL != gitHostingLiteral(review.URL, false) || review.Number < 1 {
		return ""
	}
	section := "/pull/"
	if target.Provider == workspace.GitHostingGitLab {
		section = "/-/merge_requests/"
	} else if target.Provider != workspace.GitHostingGitHub || target.Host != "github.com" {
		return ""
	}
	path := "/" + target.Project + section + strconv.Itoa(review.Number)
	if u.Path == path || (target.Provider == workspace.GitHostingGitHub && strings.EqualFold(u.Path, path)) {
		return review.URL
	}
	return ""
}
