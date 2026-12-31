package settingspages

import (
	tea "charm.land/bubbletea/v2"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"crude/agent/provider"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestAccountCatalogFilterAndScrollbarWithThousandAccounts(t *testing.T) {
	th := theme.DefaultDark()
	accounts := make(map[string]provider.Account, 1000)
	for i := range 1000 {
		id := fmt.Sprintf("account-%04d", i)
		accounts[id] = provider.Account{ID: id, ProviderID: "openrouter", Label: id, APIKey: "not-for-display", Connection: provider.DefaultTemplates()["openrouter"]}
	}
	m := New(th, setting.App{Accounts: accounts}, nil)
	s := NewSurface(th, m)
	openAccounts(s)
	host := ui.NewHost(th, s)
	host.Resize(124, 28)
	host.Layout()
	host.Focus(WorkspaceSettingsAccountFilterID)
	for _, letter := range "account-0999" {
		host.Handle(tea.KeyPressMsg{Code: letter, Text: string(letter)})
	}
	if rows := m.accountRows(); len(rows) != 1 || rows[0].ID != "account-0999" {
		t.Fatalf("filtered rows=%d want the last account", len(rows))
	}
	buf := surface.NewCellBuffer(124, 28)
	host.Paint(buf)
	if out := bufferPlain(buf); !strings.Contains(out, "account-0999") || !strings.Contains(out, "Add account") || strings.Contains(out, "not-for-display") {
		t.Fatalf("filter leaked or hid account controls:\n%s", out)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	host.Layout()
	if len(m.accountRows()) != 1000 || !s.accountScroll.Needed() {
		t.Fatal("clearing the filter did not restore the scrollable catalog")
	}
	track := s.accountScroll.Bounds()
	top, _ := s.accounts.table.Scroll().ThumbBounds(track.H)
	click := host.Handle(tea.MouseClickMsg{X: track.X, Y: track.Y + top, Button: tea.MouseLeft})
	if !click.Handled || !s.accountScroll.IsDragging() {
		t.Fatal("scrollbar thumb click did not capture the pointer")
	}
	motion := host.Handle(tea.MouseMotionMsg{X: track.X, Y: track.Y + track.H + 3, Button: tea.MouseLeft})
	if !motion.Handled || s.accounts.table.Scroll().Offset() != s.accounts.table.Scroll().MaxOffset() {
		t.Fatal("captured scrollbar drag did not reach the last account")
	}
	host.Handle(tea.MouseReleaseMsg{X: track.X, Y: track.Y + track.H + 3, Button: tea.MouseLeft})
	if got, want := s.accounts.table.Scroll().Offset(), s.accounts.table.Scroll().MaxOffset(); got != want {
		t.Fatalf("catalog release snapped to selected row: %d/%d", got, want)
	}
	buf = surface.NewCellBuffer(124, 28)
	host.Paint(buf)
	if !strings.Contains(bufferPlain(buf), "account-0999") {
		t.Fatal("dragged catalog to bottom without painting last account")
	}
	host.MarkLayout()
	host.Layout()
	if got, want := s.accounts.table.Scroll().Offset(), s.accounts.table.Scroll().MaxOffset(); got != want {
		t.Fatalf("settled frame snapped back to selected account: %d/%d", got, want)
	}
}

func TestAccountNoticeStaysAboveActionsAtBothWidths(t *testing.T) {
	th := theme.DefaultDark()
	m := New(th, accountSettingsFixture(), nil)
	s := NewSurface(th, m)
	openAccounts(s)
	m.accountError = "Account could not be saved"
	host := ui.NewHost(th, s)
	for _, size := range []ui.Size{{W: 124, H: 28}, {W: 70, H: 18}} {
		host.Resize(size.W, size.H)
		host.Layout()
		buf := surface.NewCellBuffer(size.W, size.H)
		host.Paint(buf)
		noticeY := min(s.accountAdd.Bounds().Y, s.accountBar.Bounds().Y) - 2
		if gap := strings.TrimSpace(settingsRow(buf, noticeY+1, size.W)); gap != "" {
			t.Fatalf("size=%+v expected an empty row above actions, got %q", size, gap)
		}
		if notice := settingsRow(buf, noticeY, size.W); !strings.Contains(notice, "Account could not be saved") {
			t.Fatalf("size=%+v notice missing from reserved row: %q", size, notice)
		}
		for _, actionY := range []int{s.accountAdd.Bounds().Y, s.accountBar.Bounds().Y, s.accountMoreBar.Bounds().Y} {
			if actions := settingsRow(buf, actionY, size.W); strings.Contains(actions, "Account could not be saved") {
				t.Fatalf("size=%+v notice painted over account action row: %q", size, actions)
			}
		}
		if s.accounts.Bounds().Y+s.accounts.Bounds().H > noticeY {
			t.Fatalf("size=%+v account rows overlap notice row", size)
		}
	}
}

func TestCatalogActionsShareBottomAnchorAndMeasuredGaps(t *testing.T) {
	th := theme.DefaultDark()
	m := New(th, accountSettingsFixture(), nil)
	s := NewSurface(th, m)
	host := ui.NewHost(th, s)
	for _, size := range []ui.Size{{W: 124, H: 28}, {W: 88, H: 24}, {W: 70, H: 18}} {
		host.Resize(size.W, size.H)
		// Collections have no field help or reserved blank rows below actions.
		lastRow := size.H - bottomPad - 1
		for _, catalog := range []string{"agents", "accounts"} {
			switch catalog {
			case "agents":
				m.SelectCategory(catAgents)
			case "accounts":
				m.SelectCategory(catAccounts)
			}
			s.refreshForm()
			host.MarkLayout()
			host.Layout()
			groups := []*ui.ActionBar{s.agents.bar}
			table := s.agents.table.Bounds()
			xOffset, yOffset := s.agents.Bounds().X, s.agents.Bounds().Y
			if catalog == "agents" && s.agents.stackActions {
				groups = append(groups, s.agents.more)
			}
			if catalog == "accounts" {
				groups = []*ui.ActionBar{s.accountAdd, s.accountBar, s.accountMoreBar}
				table = s.accounts.Bounds()
				xOffset, yOffset = 0, 0
			}
			if groups[len(groups)-1].Bounds().Y+yOffset != lastRow || groups[0].Bounds().X+xOffset != s.contentRect.X {
				t.Fatalf("%s at %+v: actions lack shared bottom/left anchors: %+v, %+v", catalog, size, groups[0].Bounds(), groups[len(groups)-1].Bounds())
			}
			first := groups[0].Bounds().Y + yOffset
			end := first - 1
			if catalog == "agents" && s.agents.collectionSummary() != "" {
				end--
			}
			if table.Y+yOffset+table.H != end {
				t.Fatalf("%s at %+v: table must end at %d before the summary and action gap: %+v", catalog, size, end, table)
			}
			for i, group := range groups {
				r := group.Bounds()
				r.X += xOffset
				r.Y += yOffset
				if r.X+r.W > s.contentRect.X+s.contentRect.W || r.Y > lastRow || r.Y < lastRow-2 {
					t.Fatalf("%s at %+v: group %d extends outside its action area: %+v", catalog, size, i, r)
				}
				if i > 0 && r.Y == groups[i-1].Bounds().Y && r.X-groups[i-1].Bounds().X-groups[i-1].Bounds().W != s.tokens.ButtonGap() {
					t.Fatalf("%s at %+v: groups do not share button gap", catalog, size)
				}
			}
			buf := surface.NewCellBuffer(size.W, size.H)
			host.Paint(buf)
			for _, label := range map[string][]string{"agents": {"Add", "Edit", "Clone", "Remove"}, "accounts": {"Add account", "Edit", "Clone", "Remove"}}[catalog] {
				if !strings.Contains(bufferPlain(buf), label) {
					t.Fatalf("%s at %+v: %q is clipped or missing", catalog, size, label)
				}
			}
			// Catalog items are edited or removed individually; there is no
			// item or page reset in Application scope.
			if strings.Contains(bufferPlain(buf), "Reset") || strings.Contains(bufferPlain(buf), "Restore defaults") {
				t.Fatalf("%s at %+v: a collection offers a reset", catalog, size)
			}
		}
	}
}

func accountSettingsFixture() setting.App {
	return setting.App{

		Accounts: map[string]provider.Account{
			"home": {ID: "home", ProviderID: "openrouter", Label: "Home", APIKey: "home-secret", Connection: provider.DefaultTemplates()["openrouter"]},
			"work": {ID: "work", ProviderID: "openrouter", Label: "Work", APIKey: "work-secret", Connection: provider.DefaultTemplates()["openrouter"]},
		},
		Agents: setting.Agents{Categories: map[string]setting.Category{"default": {Provider: "openrouter", AccountID: "home", Model: "home-model"}}},
	}
}

func TestAccountTableShowsEveryConnectionAndKeepsButtonsStable(t *testing.T) {
	th := theme.DefaultDark()
	settings := accountSettingsFixture()
	for i := range 6 {
		id, service := fmt.Sprintf("account-%d", i), fmt.Sprintf("service-%d", i)
		settings.Accounts[id] = provider.Account{ID: id, ProviderID: service, Label: fmt.Sprintf("Account %d", i), APIKey: fmt.Sprintf("private-%d", i), Connection: provider.Template{Name: fmt.Sprintf("Service %d", i), ProviderURL: "https://example.invalid/v1", APIStandard: "openai", AuthType: provider.AuthProtocol}}
	}
	m := New(th, settings, []setting.ProviderPreset{{ID: "openrouter", Name: "OpenRouter"}})
	s := NewSurface(th, m)
	m.SelectCategory(catAccounts)
	s.refreshForm()
	host := ui.NewHost(th, s)
	paint := func(w, h int) string {
		host.Resize(w, h)
		host.MarkLayout()
		host.Layout()
		buf := surface.NewCellBuffer(w, h)
		host.Paint(buf)
		return bufferPlain(buf)
	}
	for frame := range 20 {
		out := paint(124, 24)
		for _, want := range []string{"Connection", "Account", "Credentials", "OpenRouter", "Home", "Work", "Add account", "Clone", "Remove"} {
			if !strings.Contains(out, want) {
				t.Fatalf("frame %d missing %q:\n%s", frame, want, out)
			}
		}
		for i := range 6 {
			if !strings.Contains(out, fmt.Sprintf("Account %d", i)) || strings.Contains(out, fmt.Sprintf("private-%d", i)) {
				t.Fatalf("frame %d hid or leaked account %d:\n%s", frame, i, out)
			}
		}
		s.SetModel(m)
	}
	if out := paint(64, 24); !strings.Contains(out, "Account") || !strings.Contains(out, "Connection") || !strings.Contains(out, "Add account") || !strings.Contains(out, "Account 5") {
		t.Fatalf("narrow account table lost header, add control, or rows:\n%s", out)
	}
}

func TestAccountCloneRequiresCompleteEditorBeforeRowExists(t *testing.T) {
	m := New(theme.DefaultDark(), accountSettingsFixture(), []setting.ProviderPreset{{ID: "openrouter", Name: "OpenRouter"}})
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAccounts)
	s.refreshForm()
	m.selectAccount("work")
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.clone"})
	if m.accountEditor == nil || m.accountEditor.draft.ID == "work" || m.accountEditor.draft.ProviderID != "openrouter" || m.accountEditor.draft.APIKey != "" || m.accountEditor.draft.OAuth != nil || m.accountEditor.draft.Connection.ProviderURL != m.accounts["work"].Connection.ProviderURL || len(m.accounts) != 2 {
		t.Fatal("Clone did not open a detached connection copy without credentials")
	}
	if result := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.commit"}); result.Cmd != nil || len(m.accounts) != 2 {
		t.Fatal("incomplete account entered the table")
	}
	m.SetValueForTest(catAccounts, fieldAccountLabel, "Team")
	m.SetValueForTest(catAccounts, fieldAPIKey, "team-secret")
	result := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.commit"})
	if result.Cmd == nil {
		t.Fatalf("valid Add action did not request persistence: %s", m.accountError)
	}
	request, ok := result.Cmd().(AccountChangeMsg)
	if !ok || request.Change.Before != nil || request.Change.After == nil || request.Change.After.Label != "Team" || request.Change.After.APIKey != "team-secret" {
		t.Fatalf("wrong account-only request: %+v", request)
	}
	if len(m.accounts) != 2 || m.AppSettings().Agents.Categories["default"].AccountID != "home" {
		t.Fatal("new account changed the Main Agent before persistence acknowledgement")
	}
	settings := accountSettingsFixture()
	settings.Accounts[request.Change.ID] = *request.Change.After
	m.Update(AccountChangeResultMsg{Target: m, Change: request.Change, Settings: settings})
	if len(m.accounts) != 3 || m.accounts[request.Change.ID].Label != "Team" || m.AppSettings().Agents.Categories["default"].AccountID != "home" || m.accountEditor != nil {
		t.Fatal("acknowledged account changed the Main Agent")
	}
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.clone"})
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.cancel-edit"})
	if len(m.accounts) != 3 || m.accountEditor != nil {
		t.Fatal("cancel created an account")
	}
}

func TestAccountEditRemovalAndSelectionDoNotRewriteOtherSessions(t *testing.T) {
	m := New(theme.DefaultDark(), accountSettingsFixture(), []setting.ProviderPreset{{ID: "openrouter", Name: "OpenRouter"}})
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAccounts)
	s.refreshForm()
	m.selectAccount("work")
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	m.SetValueForTest(catAccounts, fieldAccountLabel, "Team")
	m.SetValueForTest(catAccounts, fieldAPIKey, "team-key")
	change := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.commit"}).Cmd().(AccountChangeMsg).Change
	if change.Before.APIKey != "work-secret" || change.After.APIKey != "team-key" || m.accounts["work"].APIKey != "work-secret" || m.AppSettings().Agents.Categories["default"].AccountID != "home" {
		t.Fatal("editing Work changed saved credentials or session routing before acknowledgement")
	}
	m.Update(AccountChangeResultMsg{Target: m, Change: change, Err: fmt.Errorf("write failed")})
	if m.accountEditor == nil || m.accounts["work"].APIKey != "work-secret" || !strings.Contains(m.accountError, "write failed") {
		t.Fatal("failed save discarded editor or changed persisted account")
	}
	// Back is cancel: the failed edit is discarded and the table restored.
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.cancel-edit"})
	if m.accountEditor != nil || m.accounts["work"].APIKey != "work-secret" {
		t.Fatal("Back failed to discard the editor and restore the account table")
	}
	remove := settingsPrompt(t, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.remove"}))
	if remove.Kind != PromptRemoveAccount || remove.Target != m || remove.ID != "work" || remove.Label != "Work" || !s.PromptRelevant(remove) || len(m.accounts) != 2 {
		t.Fatalf("remove did not request a safe, owner-bound prompt: %+v", remove)
	}
	request := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.confirm-remove", Payload: remove.ID}).Cmd().(AccountChangeMsg)
	if request.Target != m || request.Change.After != nil || request.Change.Before.ID != "work" || len(m.accounts) != 2 {
		t.Fatal("accepted prompt mutated the account before persistence")
	}
}

func paintAccountSurface(t *testing.T, s *WorkspaceSettingsSurface, w, h int) *surface.CellBuffer {
	t.Helper()
	host := ui.NewHost(theme.DefaultDark(), s)
	host.Resize(w, h)
	host.Layout()
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	return buf
}

func TestAccountEditorOAuthResultsAreDraftScoped(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{Accounts: map[string]provider.Account{"personal": {ID: "personal", ProviderID: "chatgpt", Label: "Personal", OAuth: &provider.OAuthCredentials{AccessToken: "valid"}, Connection: provider.DefaultTemplates()["chatgpt"]}}}, []setting.ProviderPreset{chatgptPreset()})
	if err := m.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}
	id, gen := m.SignInRequest()
	m.cancelAccountEdit()
	m.Update(ChatGPTSignInResultMsg{AccountID: id, Generation: gen, Creds: &provider.OAuthCredentials{AccessToken: "late"}})
	if got := m.accounts["personal"].OAuth.AccessToken; got != "valid" {
		t.Fatalf("closed editor accepted late OAuth result: %q", got)
	}
	if err := m.beginAccountEdit(true, "chatgpt"); err != nil {
		t.Fatal(err)
	}
	id, gen = m.SignInRequest()
	m.Update(ChatGPTSignInResultMsg{AccountID: id, Generation: gen, Creds: &provider.OAuthCredentials{AccessToken: "new"}})
	if m.accountEditor.draft.OAuth == nil || m.accountEditor.draft.OAuth.AccessToken != "new" || len(m.accounts) != 1 {
		t.Fatal("OAuth result did not stay in new account draft")
	}
}

func TestAccountModelFetchUsesEditedUnsavedKey(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{Accounts: map[string]provider.Account{"router": {ID: "router", ProviderID: "openrouter", Label: "Work", APIKey: "original", Connection: provider.Template{ProviderURL: "https://openrouter.ai/api/v1", APIStandard: "openai"}}}}, []setting.ProviderPreset{{ID: "custom", Name: "Custom"}, {ID: "openrouter", Name: "OpenRouter"}})
	m.selectAccount("router")
	if err := m.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}
	m.SetValueForTest(catAccounts, fieldAPIKey, "draft-key")
	request := m.fetchModelsForAccountCmd("openrouter", "router")().(FetchModelsMsg)
	if request.Account.APIKey != "draft-key" || request.BaseURL != "https://openrouter.ai/api/v1" || m.accounts["router"].APIKey != "original" {
		t.Fatalf("model discovery changed saved credentials or ignored edited key: %+v", request)
	}
}

// Accounts belong to the application. A workspace-scoped model never shows
// the roster; the shell opens the Accounts page in Application scope.
func TestAccountsUnavailableInWorkspaceScope(t *testing.T) {
	m := New(theme.DefaultDark(), accountSettingsFixture(), []setting.ProviderPreset{{ID: "openrouter", Name: "OpenRouter"}})
	m.SelectCategory(catAccounts)
	m.SetScope(setting.ScopeWorkspace)
	s := NewSurface(theme.DefaultDark(), m)
	if m.SelectedCategory() == catAccounts || s.accountsOpen() {
		t.Fatal("workspace settings exposed application accounts or credentials")
	}
}

// Right-click on a selection removes several accounts after one
// confirmation. The core removes them one at a time; each result continues
// with the next account and the last reports the whole group.
func TestAccountGroupRemovalFromTheRowMenu(t *testing.T) {
	m := New(theme.DefaultDark(), accountSettingsFixture(), []setting.ProviderPreset{{ID: "openrouter", Name: "OpenRouter"}})
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAccounts)
	s.refreshForm()
	paintAccountSurface(t, s, 120, 30)
	table := s.accounts.table
	for _, row := range table.Rows() {
		table.Marks().Toggle(row.ID)
	}
	if !s.accountMoreBar.ActionEnabled("settings.account.remove") {
		s.syncAccountControls()
		if !s.accountMoreBar.ActionEnabled("settings.account.remove") {
			t.Fatal("Remove is off for a selection of accounts")
		}
	}
	var results []ui.EventResult
	menu := s.RowMenu(s.rowTarget(table.Rows()[0].ID), func(r ui.EventResult) { results = append(results, r) }, func(string) tea.Cmd { return nil })
	label := fmt.Sprintf("Remove %d accounts…", len(table.Rows()))
	chosen := false
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			if item.Label == label {
				item.Action()
				chosen = true
			}
		}
	}
	if !chosen {
		t.Fatalf("row menu has no %q", label)
	}
	prompt := settingsPrompt(t, results[len(results)-1])
	if prompt.Kind != PromptRemoveAccount || len(prompt.IDs) != 2 || !s.PromptRelevant(prompt) || len(m.accounts) != 2 {
		t.Fatalf("group removal prompt = %+v", prompt)
	}
	first := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.confirm-remove-group", Payload: prompt.IDs}).Cmd().(AccountChangeMsg)
	if first.Change.After != nil || first.Change.Before.ID != prompt.IDs[0] || len(m.accounts) != 2 {
		t.Fatalf("first removal = %+v", first.Change)
	}
	m.Update(AccountChangeResultMsg{Target: m, Change: first.Change})
	next := m.AccountRemovedModel(m.appDefaults, m.appDefaults, setting.WorkspaceOverrides{}, first.Change.ID)
	s.SetModel(next)
	cmd, done := s.ContinueAccountRemovals()
	if cmd == nil || done != "" {
		t.Fatalf("group stopped after the first account: done = %q", done)
	}
	second := cmd().(AccountChangeMsg)
	if second.Target != next || second.Change.Before.ID != prompt.IDs[1] {
		t.Fatalf("second removal = %+v", second.Change)
	}
	next.Update(AccountChangeResultMsg{Target: next, Change: second.Change})
	last := next.AccountRemovedModel(next.appDefaults, next.appDefaults, setting.WorkspaceOverrides{}, second.Change.ID)
	s.SetModel(last)
	if cmd, done := s.ContinueAccountRemovals(); cmd != nil || done != "Removed 2 accounts." {
		t.Fatalf("group result = %q", done)
	}
}

// The reported defect: checking one account and choosing Remove cleared the
// check before the confirmation opened, so Keep account came back to an
// empty selection. The check stays until the account is gone.
func TestAccountRemoveKeepsTheCheckedRowUntilConfirmed(t *testing.T) {
	m := New(theme.DefaultDark(), accountSettingsFixture(), []setting.ProviderPreset{{ID: "openrouter", Name: "OpenRouter"}})
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAccounts)
	s.refreshForm()
	host := ui.NewHost(theme.DefaultDark(), s)
	host.Resize(120, 30)
	paint := func() []string {
		host.Layout()
		buf := surface.NewCellBuffer(120, 30)
		host.Paint(buf)
		return strings.Split(bufferPlain(buf), "\n")
	}
	find := func(rows []string, text string) (int, int) {
		t.Helper()
		for y, row := range rows {
			if before, _, found := strings.Cut(row, text); found {
				return utf8.RuneCountInString(before), y
			}
		}
		t.Fatalf("%q is not painted:\n%s", text, strings.Join(rows, "\n"))
		return 0, 0
	}
	click := func(x, y int, mod tea.KeyMod) ui.EventResult {
		result := host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: mod})
		if release := host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: mod}); release.Cmd != nil {
			result = release
		}
		return result
	}
	rows := paint()
	_, workY := find(rows, "Work")
	box := s.accounts.table
	// Check Work with its checkbox, as the person in the report did.
	r, _ := host.ScreenRect(box.ID())
	click(r.X+1, workY, 0)
	if !box.Marks().Has("work") || box.Marks().Count() != 1 {
		t.Fatalf("the checkbox did not check Work: %d checked", box.Marks().Count())
	}
	// While a row is checked, a click on another row checks it too, and one
	// more click takes the check away. It opens nothing.
	_, homeY := find(paint(), "Home")
	click(r.X+12, homeY, 0)
	if !box.Marks().Has("work") || !box.Marks().Has("home") {
		t.Fatal("a click on another row did not check it")
	}
	click(r.X+12, homeY, 0)
	if !box.Marks().Has("work") || box.Marks().Count() != 1 {
		t.Fatal("a second click did not take the check away")
	}
	x, y := find(paint(), "[ Remove ]")
	prompt := settingsPrompt(t, click(x+2, y, 0))
	if prompt.Kind != PromptRemoveAccount || prompt.ID != "work" || !s.PromptRelevant(prompt) || len(m.accounts) != 2 {
		t.Fatalf("Remove asked about %+v", prompt)
	}
	// The confirmation is open: Work is still checked, as Keep account
	// leaves it.
	rows = paint()
	if _, y := find(rows, "Work"); !box.Marks().Has("work") || !strings.Contains(rows[y], "[x]") {
		t.Fatalf("the confirmation cleared the check:\n%s", rows[y])
	}
	// Remove account acts on exactly the checked account.
	cmd := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.confirm-remove", Payload: prompt.ID}).Cmd
	if cmd == nil {
		t.Fatal("Remove account did nothing")
	}
	if change, ok := cmd().(AccountChangeMsg); !ok || change.Change.Before.ID != "work" || change.Change.After != nil {
		t.Fatalf("Remove account sent %+v", change)
	}
}
