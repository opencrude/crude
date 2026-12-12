package settingspages

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func tableText(t *testing.T, rows [][]string) string {
	t.Helper()
	var b strings.Builder
	for _, row := range rows {
		b.WriteString(strings.Join(row, " | "))
		b.WriteString("\n")
	}
	return b.String()
}

// A tester could not tell which account an agent runs on: the list showed
// "Built-in" in a Role column. Each row now names the account and the model
// the agent runs on, and the agent it follows when it inherits them.
func TestAgentsListNamesTheAccountEachAgentRunsOn(t *testing.T) {
	app := agentBindingFixture()
	off := false
	app.Agents.Categories["crafter"] = setting.Category{AccountID: "other-account", Model: "example-crafter-model", Enabled: &off}
	app.Agents.AgentProfiles["red"] = setting.AgentProfile{Category: "crafter"}
	app.Agents.AgentProfiles["gone"] = setting.AgentProfile{Category: "researcher", AccountID: "d1d2d3d4e5e6f7f8a9b0c1d2e3f4a5b6", Model: "kept-model"}
	m := New(theme.DefaultDark(), app, nil)
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAgents)
	s.agents.refreshRows()
	var rows [][]string
	for _, row := range s.agents.table.Rows() {
		var cells []string
		for _, cell := range row.Cells {
			cells = append(cells, cell.Text)
		}
		rows = append(rows, cells)
	}
	got := tableText(t, rows)
	for _, want := range []string{
		"Main Agent | Example account | example-main-model",
		"Researcher | Example account · Main Agent | example-main-model · Main Agent",
		"Crafter · Off | Other account | example-crafter-model",
		"Errand | Example account | example-errand-model",
		"red · Crafter | Other account · Crafter | example-crafter-model · Crafter",
		"gone · Researcher | Removed account | kept-model",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing row %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Built-in") || strings.Contains(got, "d1d2d3d4") {
		t.Fatalf("the list shows filler or an account ID:\n%s", got)
	}
	painted := bufferPlain(paintAccountSurface(t, s, 140, 30))
	for _, want := range []string{"Agent", "Account", "Model", "Example account · Main Agent", "Other account"} {
		if !strings.Contains(painted, want) {
			t.Fatalf("the painted list lacks %q:\n%s", want, painted)
		}
	}
}

// The Accounts list leads with each account's name and says which agents run
// on it; it never shows a credential.
func TestAccountsListLeadsWithTheNameAndItsAgents(t *testing.T) {
	app := agentBindingFixture()
	for id, account := range app.Accounts {
		account.APIKey = "secret-" + id
		app.Accounts[id] = account
	}
	app.Agents.Categories["crafter"] = setting.Category{AccountID: "other-account", Model: "example-crafter-model"}
	app.Accounts["idle"] = provider.Account{ID: "idle", ProviderID: "custom", Label: "Idle account", Connection: provider.Template{Name: "Spare", APIStandard: "openai"}}
	m := New(theme.DefaultDark(), app, nil)
	var rows [][]string
	for _, row := range m.accountRows() {
		var cells []string
		for _, cell := range row.Cells {
			cells = append(cells, cell.Text)
		}
		rows = append(rows, cells)
	}
	got := tableText(t, rows)
	for _, want := range []string{
		"Example account | custom | 5 Agents | API key configured",
		"Idle account | Spare | No agent | No credentials",
		"Other account | ollama-cloud | 1 Agent | API key configured",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing row %q:\n%s", want, got)
		}
	}
	if !strings.HasPrefix(got, "Example account") {
		t.Fatalf("rows are not sorted by account name:\n%s", got)
	}
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAccounts)
	s.refreshForm()
	for _, width := range []int{140, 64} {
		painted := bufferPlain(paintAccountSurface(t, s, width, 24))
		if strings.Contains(painted, "secret-") {
			t.Fatalf("the list painted a credential at %d columns:\n%s", width, painted)
		}
		if !strings.Contains(painted, "Example account") || !strings.Contains(painted, "Account") {
			t.Fatalf("the list lost the account name at %d columns:\n%s", width, painted)
		}
	}
	// The first columns stay together at their measured widths, as in Agents.
	for _, width := range []int{160, 54, 102, 220} {
		paintAccountSurface(t, s, width, 24)
		name, ok := s.accounts.table.CellBounds(0, 0)
		connection, ok2 := s.accounts.table.CellBounds(0, 1)
		if !ok || !ok2 || name.W != len("Example account") || connection.X != name.X+name.W+ui.TableMinGap {
			t.Fatalf("width %d: account=%+v connection=%+v", width, name, connection)
		}
	}
	if painted := bufferPlain(paintAccountSurface(t, s, 140, 24)); !strings.Contains(painted, "Used by") {
		t.Fatalf("the wide list has no Used by column:\n%s", painted)
	}
}

// The Used by column states the agent count as a link and opens the names in
// a vertical list on hover, with a scrollbar when the list is long.
func TestAccountsUsedByCountOpensTheAgentNamesOnHover(t *testing.T) {
	app := agentBindingFixture()
	for i := range 20 {
		app.Agents.AgentProfiles[fmt.Sprintf("agent-%02d", i)] = setting.AgentProfile{Category: "researcher"}
	}
	th := theme.DefaultDark()
	m := New(th, app, nil)
	s := NewSurface(th, m)
	openAccounts(s)
	host := ui.NewHost(th, s)
	host.Resize(130, 30)
	host.Layout()

	used, row := -1, -1
	for i, col := range s.accounts.table.Columns() {
		if col.ID == "used" {
			used = i
		}
	}
	for i, r := range s.accounts.table.Rows() {
		if r.ID == "example-account" {
			row = i
			want := fmt.Sprintf("%d Agents", len(m.accountUsers()["example-account"]))
			if got := r.Cells[used].Text; got != want {
				t.Fatalf("Used by cell=%q want %q", got, want)
			}
			if len(r.Cells[used].Text) > 12 || strings.Contains(r.Cells[used].Text, ",") {
				t.Fatalf("the cell still lists the agent names: %q", r.Cells[used].Text)
			}
		}
	}
	if used < 0 || row < 0 {
		t.Fatalf("used column=%d account row=%d", used, row)
	}
	cell, ok := s.accounts.table.CellBounds(row, used)
	if !ok {
		t.Fatal("the account's Used by cell is not visible")
	}
	bounds := s.accounts.Bounds()
	x, y := bounds.X+cell.X+1, bounds.Y+cell.Y
	host.Handle(tea.MouseMotionMsg{X: x, Y: y})
	buf := surface.NewCellBuffer(130, 30)
	host.Paint(buf)
	plain := bufferPlain(buf)
	for _, name := range []string{"Main Agent", "Researcher", "agent-00"} {
		if !strings.Contains(plain, name) {
			t.Fatalf("the hover list does not show %q:\n%s", name, plain)
		}
	}
	if strings.Contains(plain, "agent-19") {
		t.Fatalf("a long list shows every name without scrolling:\n%s", plain)
	}
	// The wheel over the open list scrolls its names, not the accounts.
	for range 12 {
		host.Handle(tea.MouseWheelMsg{X: x, Y: y + 2, Button: tea.MouseWheelDown})
	}
	buf = surface.NewCellBuffer(130, 30)
	host.Paint(buf)
	plain = bufferPlain(buf)
	if strings.Contains(plain, "Main Agent") || !strings.Contains(plain, "reviewer") {
		t.Fatalf("the hover list did not scroll to its last names:\n%s", plain)
	}
}
