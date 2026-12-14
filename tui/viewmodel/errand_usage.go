package viewmodel

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/rendering"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/accounting"
	"crude/types/setting"
)

const usageSectionLabel = "OAuth usage"

// Only the selected account refreshes in the background. Opening the menu
// reads the other saved sign-ins, with at most two account reads in flight.
type headerUsage struct {
	accounts    []*usageAccount
	selected    *usageAccount
	pinned      string
	next        time.Time
	round       time.Time
	initialized bool
}

type usageAccount struct {
	usageIdentity
	supported bool
	cancel    context.CancelFunc
	read      time.Time
	detail    string
	remaining int // -1 when the provider did not report a percentage
}

type usageIdentity struct {
	id, name, endpoint, protocol, auth string
}

type headerUsageResult struct {
	account *usageAccount
	usage   accounting.PlanUsage
	failed  bool
}

func (m *App) resetHeaderUsage() {
	for _, a := range m.errand.usage.accounts {
		if a.cancel != nil {
			a.cancel()
		}
	}
	m.errand.usage = headerUsage{}
	if m.errand.menu != nil && m.errand.menu == m.LastContextMenu {
		m.closeContextMenu()
	}
}

func (m *App) loadHeaderUsage() {
	if !m.errand.usage.initialized && m.ws != nil {
		m.syncHeaderUsage()
	}
}

func (m *App) syncHeaderUsage() {
	u := &m.errand.usage
	cfg := m.ws.AppDefaults()
	var roster []usageIdentity
	for _, id := range settingsui.AccountOrder(cfg.Accounts) {
		if a := cfg.Accounts[id]; a.OAuth != nil {
			roster = append(roster, usageIdentity{
				id: id, name: rendering.SanitizeForTerminal(setting.AccountName(cfg.Accounts, id)),
				endpoint: a.Connection.ProviderURL, protocol: a.Connection.APIStandard, auth: a.Connection.AuthType,
			})
		}
	}
	// A preferences commit can update the pin without changing the accounts.
	// Preserve the cached readings and any in-flight requests in that case.
	same := u.initialized && len(roster) == len(u.accounts)
	for i, entry := range roster {
		if !same || entry != u.accounts[i].usageIdentity {
			same = false
			break
		}
	}
	if same {
		if cfg.UI.UsageAccount != u.pinned {
			u.selectAccount(cfg.UI.UsageAccount)
			m.refreshUsageMenu()
		}
		return
	}
	if u.initialized {
		m.resetHeaderUsage()
	}
	u.initialized = true
	for _, entry := range roster {
		a := &usageAccount{usageIdentity: entry, supported: provider.PlanUsageSupported(cfg.Accounts[entry.id].Connection), remaining: -1, detail: "Reading…"}
		if !a.supported {
			a.detail = "Not reported"
		}
		u.accounts = append(u.accounts, a)
	}
	u.selectAccount(cfg.UI.UsageAccount)
}

func (u *headerUsage) selectAccount(id string) {
	u.pinned = id
	u.selected = nil
	for _, a := range u.accounts {
		if u.selected == nil || id == a.id {
			u.selected = a
		}
	}
	u.next = time.Time{}
}

func (m *App) headerUsageTick(now time.Time) tea.Cmd {
	u := &m.errand.usage
	if now.Before(u.next) || m.ws == nil || m.ws.RootPath() == "" || m.ws.RootPath() == "." || m.workspaces.attachPending {
		return nil
	}
	m.loadHeaderUsage()
	u.next = now.Add(5 * time.Minute)
	return m.readHeaderUsage(now)
}

func (m *App) readHeaderUsage(now time.Time) tea.Cmd {
	u := &m.errand.usage
	u.round = now
	return m.continueHeaderUsage()
}

func (m *App) continueHeaderUsage() tea.Cmd {
	u := &m.errand.usage
	open := m.errand.menu != nil && m.LastContextMenu == m.errand.menu
	available := 2
	for _, a := range u.accounts {
		if a.cancel != nil {
			available--
		}
	}
	var cmds []tea.Cmd
	start := func(a *usageAccount) {
		if a == nil || !a.supported || a.cancel != nil || available == 0 || u.round.Sub(a.read) < 30*time.Second {
			return
		}
		available--
		read := m.ws.PreparePlanUsage(a.id)
		base, cancel := context.WithCancel(context.Background())
		a.cancel = cancel
		cmds = append(cmds, m.clientIOCommand(base, func(ctx context.Context) tea.Msg {
			defer cancel()
			data, err := read(ctx)
			return headerUsageResult{account: a, usage: data, failed: err != nil}
		}))
	}
	start(u.selected)
	if open {
		for _, a := range u.accounts {
			start(a)
		}
	}
	return tea.Batch(cmds...)
}

func (m *App) applyHeaderUsage(msg headerUsageResult) tea.Cmd {
	// Roster replacement allocates fresh owners, even for the same ID.
	for _, a := range m.errand.usage.accounts {
		if a != msg.account || a.cancel == nil {
			continue
		}
		a.cancel = nil
		a.read = time.Now()
		a.remaining, a.detail = usageSummary(msg.usage, msg.failed)
		m.refreshUsageMenu()
		m.forceFrame()
		return m.continueHeaderUsage()
	}
	return nil
}

func usageSummary(data accounting.PlanUsage, failed bool) (int, string) {
	if failed {
		return -1, "Unavailable"
	}
	left := -1
	var values []string
	add := func(name string, n int) {
		n = max(0, min(100, n))
		if left < 0 || n < left {
			left = n
		}
		values = append(values, fmt.Sprintf("%s %d%%", name, n))
	}
	for _, w := range data.Windows {
		add(settingsui.PlanWindowName(w.Minutes), 100-w.UsedPercent)
	}
	if data.Monthly != nil {
		add("Monthly", data.Monthly.RemainingPercent)
	}
	if data.LimitReached || data.SpendReached || data.AllowedKnown && !data.Allowed {
		return 0, "Limit reached"
	}
	if left < 0 {
		if data.Credits != nil {
			if data.Credits.Unlimited {
				return -1, "Unlimited"
			}
			if data.Credits.Balance != "" {
				return -1, rendering.SanitizeForTerminal(data.Credits.Balance) + " credits"
			}
		}
		return -1, "Not reported"
	}
	return left, strings.Join(values, " · ") + " left"
}

func (m *App) usageSection() ui.ContextMenuSection {
	u := &m.errand.usage
	section := ui.ContextMenuSection{SectionLabel: usageSectionLabel}
	for _, a := range u.accounts {
		action := "Pin "
		if a.id == u.pinned {
			action = "Unpin "
		}
		name, detail := a.name, a.detail
		// Keep the limiting percentage visible beside long account labels.
		// Reserve room for the frame, check mark and gap between columns.
		if m.width > 0 {
			room := m.width - 12 - rendering.VisibleWidth(action)
			if a.remaining >= 0 && rendering.VisibleWidth(name)+rendering.VisibleWidth(detail) > room {
				detail = fmt.Sprintf("%d%% left", a.remaining)
			}
			name = rendering.TruncateMiddleVisual(name, max(4, room-rendering.VisibleWidth(detail)), "…")
		}
		section.Items = append(section.Items, ui.ContextMenuItem{ID: "usage/" + a.id, Label: action + name, Detail: detail, Checked: a == u.selected, Action: func() {
			edit := setting.Edit{Path: []string{"ui", "usage_account"}}
			notice := "The first OAuth account now shows on the star."
			if a.id != u.pinned {
				edit.After, _ = json.Marshal(a.id)
				notice = "Pinned " + a.name + " to the star."
			}
			m.menus.command = m.saveSettingsShortcut(setting.ScopeApplication, []setting.Edit{edit}, notice, nil, 0)
		}})
	}
	return section
}

func (m *App) refreshUsageMenu() {
	menu := m.errand.menu
	if menu == nil || menu != m.LastContextMenu {
		return
	}
	for i, section := range menu.Sections {
		if section.SectionLabel != usageSectionLabel {
			continue
		}
		_, fw, frame := m.contextMenuLevel(0)
		if fw == nil {
			return
		}
		ui.SyncContextMenuCursor(frame, menu)
		menu.Sections[i] = m.usageSection()
		menu.Build()
		ui.RefreshContextMenu(frame)
		w, h := m.contextMenuSize(ui.ContextMenuPopupWidth(menu), ui.ContextMenuPopupHeight(menu))
		fw.SetSize(w, h)
		if place := m.menus.placeRoot; place != nil {
			fw.SetPosition(place(w, h))
		}
		return
	}
}
