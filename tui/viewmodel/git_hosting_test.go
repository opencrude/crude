package viewmodel

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/workspace"
)

type scriptedGitHosting struct {
	shellport.GitService
	shellport.GitRemoteSelection
	resolve func(string, workspace.GitHostingProvider) (workspace.GitHostingTarget, error)
	list    func(workspace.GitHostingListRequest) ([]workspace.GitHostingReview, error)
	view    func(workspace.GitHostingViewRequest) (workspace.GitHostingReview, error)
}

func (s scriptedGitHosting) Remotes(context.Context) ([]workspace.GitRemote, error) {
	return []workspace.GitRemote{{Name: "upstream", FetchURL: "https://identity:secret@example.test/group/repo"}, {Name: "origin"}}, nil
}

func (s scriptedGitHosting) HostingTarget(_ context.Context, remote string, provider workspace.GitHostingProvider) (workspace.GitHostingTarget, error) {
	return s.resolve(remote, provider)
}

func (s scriptedGitHosting) ListHostingReviews(_ context.Context, request workspace.GitHostingListRequest) ([]workspace.GitHostingReview, error) {
	return s.list(request)
}

func (s scriptedGitHosting) ViewHostingReview(_ context.Context, request workspace.GitHostingViewRequest) (workspace.GitHostingReview, error) {
	return s.view(request)
}

func TestGitHostingReviewJourney(t *testing.T) {
	for _, tc := range []struct {
		provider                              workspace.GitHostingProvider
		choice, host, project, section, label string
	}{
		{workspace.GitHostingGitHub, "GitHub", "github.com", "group/repo", "/pull/", "#7"},
		{workspace.GitHostingGitLab, "GitLab", "gitlab.example.test", "group/sub/repo", "/-/merge_requests/", "!7"},
	} {
		t.Run(tc.choice, func(t *testing.T) {
			root := newGitRepoFixture(t)
			app := gitSyncApp(t, root)
			app.toggleWorkspacePanel(termdock.PanelGit)
			target := workspace.GitHostingTarget{Remote: "upstream", Provider: tc.provider, Host: tc.host, Project: tc.project}
			address := "https://" + tc.host + "/" + tc.project + tc.section + "7"
			review := workspace.GitHostingReview{Number: 7, Title: "\x1b[31mReview\x1b[0m\r\nTitle", Body: "First\r\nSecond\u009b\u202e", Author: "author", State: "open", URL: address, Draft: true}
			resolved := make(chan workspace.GitHostingTarget, 1)
			listed := make(chan workspace.GitHostingListRequest, 1)
			viewed := make(chan workspace.GitHostingViewRequest, 1)
			app.gitRepositoryService = scriptedGitHosting{GitService: app.ws.Git(),
				resolve: func(remote string, provider workspace.GitHostingProvider) (workspace.GitHostingTarget, error) {
					resolved <- workspace.GitHostingTarget{Remote: remote, Provider: provider}
					return target, nil
				},
				list: func(query workspace.GitHostingListRequest) ([]workspace.GitHostingReview, error) {
					listed <- query
					return []workspace.GitHostingReview{review}, nil
				},
				view: func(query workspace.GitHostingViewRequest) (workspace.GitHostingReview, error) {
					viewed <- query
					return review, nil
				},
			}
			results := make(chan tea.Msg, 8)
			t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { results <- msg }))
			apply := func() {
				t.Helper()
				select {
				case raw := <-results:
					msg, ok := raw.(gitHostingLoadedMsg)
					if !ok || msg.err != nil {
						t.Fatalf("Unexpected hosting result: %+v", raw)
					}
					app.Update(msg)
				case <-time.After(5 * time.Second):
					t.Fatal("No hosting result arrived")
				}
			}
			choose := func(label string) {
				t.Helper()
				item := findGitRefMenuItem(t, app, label)
				if item.Disabled || item.Action == nil {
					t.Fatalf("Item %q is not selectable", label)
				}
				index := 0
				for _, section := range app.LastContextMenu.Sections {
					for _, entry := range section.Items {
						if entry.Label == label {
							app.LastContextMenu.Cursor = index
							app.handleContextMenuKey(tea.KeyPressMsg{Code: tea.KeyEnter})
							return
						}
						if !entry.Disabled {
							index++
						}
					}
				}
				t.Fatalf("Item %q is not selectable", label)
			}
			app.Update(app.openGitRepositories()())
			choose("Browse pull and merge requests…")
			apply()
			choose(tc.choice)
			if description := findGitRefMenuItem(t, app, "upstream").Detail; description != "" {
				t.Fatalf("Remote picker showed an address: %q", description)
			}
			if len(resolved) != 0 || len(listed) != 0 {
				t.Fatal("Choosing the provider started work before selecting a remote")
			}
			choose("upstream")
			apply()
			if len(resolved) != 1 || <-resolved != (workspace.GitHostingTarget{Remote: "upstream", Provider: tc.provider}) || len(listed) != 0 {
				t.Fatal("The remote selection did not perform only an exact local resolution")
			}
			choose("Load open reviews")
			apply()
			if len(listed) != 1 || (<-listed) != (workspace.GitHostingListRequest{Target: target, Limit: gitHostingPageSize, Page: 1}) || len(viewed) != 0 {
				t.Fatal("The first page did not bind the selected provider and remote")
			}
			row := tc.label + " [Draft] Review Title"
			choose(row)
			apply()
			if len(viewed) != 1 || (<-viewed) != (workspace.GitHostingViewRequest{Target: target, Number: 7}) || app.gitHosting.detail == nil || app.webLink != nil {
				t.Fatal("The row did not open only its own detail")
			}
			frame := app.overlayHost.Window(gitHostingDetailOverlay).Content.(*ui.WindowFrameWidget)
			area := frame.Host().Component("git-hosting/reader/text").(*ui.TextArea)
			if text := area.Value(); !strings.Contains(text, "Review Title") || !strings.Contains(text, "First\nSecond") || strings.ContainsAny(text, "\x1b\u009b\u202e") {
				t.Fatalf("Unexpected review text: %q", text)
			}
			app.handleGitHostingDetailAction(gitHostingDetailActionMsg{detail: app.gitHosting.detail, action: "link"})
			if app.webLink == nil || app.webLink.target != address {
				t.Fatal("The link did not ask for confirmation of the exact destination")
			}
			app.overlayHost.Close(webLinkOverlay)
			app.handleGitHostingDetailAction(gitHostingDetailActionMsg{detail: app.gitHosting.detail, action: "back"})
			findGitRefMenuItem(t, app, row)
			if len(listed) != 0 {
				t.Fatal("Back did not restore the already read page")
			}
		})
	}
}

func TestGitHostingDismissalRetiresRead(t *testing.T) {
	app := gitSyncApp(t, newGitRepoFixture(t))
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.gitHosting.owner = app.currentGitHostingOwner()
	called := false
	cmd := runGitHostingRead(app, "Reviews", "Loading…", func(context.Context) (int, error) {
		called = true
		return 1, nil
	}, func(*App, int) { t.Fatal("A dismissed read reopened its menu") })
	app.closeContextMenu()
	if cmd() != nil || called {
		t.Fatal("Dismissing the loading menu let queued I/O start")
	}
	cmd = runGitHostingRead(app, "Reviews", "Loading…", func(context.Context) (int, error) { return 1, nil },
		func(*App, int) { t.Fatal("A late result reopened its menu") })
	result := cmd()
	app.closeContextMenu()
	app.Update(result)
	if app.LastContextMenu != nil {
		t.Fatal("Late hosting result changed the shell")
	}
}

func TestGitHostingReviewLinkRejectsOtherDestinations(t *testing.T) {
	target := workspace.GitHostingTarget{Provider: workspace.GitHostingGitLab, Host: "gitlab.example.test", Project: "group/sub/repo"}
	for _, raw := range []string{
		"http://gitlab.example.test/group/sub/repo/-/merge_requests/7",
		"https://elsewhere.test/group/sub/repo/-/merge_requests/7",
		"https://gitlab.example.test/group/elsewhere/repo/-/merge_requests/7",
		"https://gitlab.example.test/group/sub/repo/-/merge_requests/8",
		"https://gitlab.example.test/group/sub/repo/-/merge_requests/7?next=anything",
	} {
		if link := gitHostingReviewLink(target, workspace.GitHostingReview{Number: 7, URL: raw}); link != "" {
			t.Fatalf("Review browser accepted %q", raw)
		}
	}
}
