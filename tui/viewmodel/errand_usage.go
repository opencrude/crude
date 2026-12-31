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

const (
	usageSectionLabel = "Account usage"
	usageUnavailable  = "Unavailable"
	usageNotReported  = "Not reported"
)

// The accounts that the window shows refresh in the background: every one with
// the logos at the right edge, else only the selected one below Errand. Opening
// Errand's menu reads the others too. At most two reads are in flight.
type headerUsage struct {
	accounts    []*usageAccount
	selected    *usageAccount
	pinned      string
	next        time.Time
	round       time.Time
	interactive bool
	initialized bool
	rail        bool // the last tick found the plans on the rail
}

type usageAccount struct {
	usageIdentity
	supported bool
	cancel    context.CancelFunc
	read      time.Time
	reported  time.Time
	next      time.Time
	plan      accounting.PlanUsage // the last reading that did not fail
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
	m.activity.agents.known = false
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
	m.activity.agents.known = false
	u := &m.errand.usage
	cfg := m.ws.AppDefaults()
	if !cfg.UI.ShowUsageRingOrDefault() {
		// Off is an initialized, empty roster. Only a settings change
		// needs to read the preferences again, not every idle tick.
		if len(u.accounts) > 0 {
			m.resetHeaderUsage()
		}
		u.initialized = true
		return
	}
	var roster []usageIdentity
	for _, id := range settingsui.AccountOrder(cfg.Accounts) {
		if a := cfg.Accounts[id]; a.OAuth != nil || provider.PlanUsageSupported(a.Connection) && (a.APIKey != "" || a.Connection.APIStandard == provider.AgentProtocolID) {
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
			a.detail = usageNotReported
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
	if u.selected != nil {
		u.next = u.selected.next
	}
}

func (m *App) headerUsageTick(now time.Time) tea.Cmd {
	u := &m.errand.usage
	if rail := m.usageOnRail(); rail != u.rail {
		u.rail, u.next = rail, time.Time{} // the other place shows other accounts
	}
	if now.Before(u.next) || m.ws == nil || m.ws.RootPath() == "" || m.ws.RootPath() == "." || m.workspaces.attachPending {
		return nil
	}
	m.loadHeaderUsage()
	if u.selected == nil {
		return nil
	}
	u.next = now.Add(accounting.PlanPollInterval)
	u.round, u.interactive = now, false
	return m.continueHeaderUsage()
}

func (m *App) readHeaderUsage(now time.Time) tea.Cmd {
	u := &m.errand.usage
	if u.selected == nil {
		return nil
	}
	u.round, u.interactive = now, true
	return m.continueHeaderUsage()
}

func (m *App) continueHeaderUsage() tea.Cmd {
	u := &m.errand.usage
	open := u.interactive && m.errand.menu != nil && m.LastContextMenu == m.errand.menu
	available := 2
	for _, a := range u.accounts {
		if a.cancel != nil {
			available--
		}
	}
	var cmds []tea.Cmd
	start := func(a *usageAccount) {
		if a == nil || !a.supported || a.cancel != nil || available == 0 ||
			u.round.Before(a.next) && (!open || u.round.Sub(a.read) < accounting.PlanFreshFor) {
			return
		}
		available--
		kind := accounting.PlanBackground
		if open {
			kind = accounting.PlanSummary
		}
		read := m.ws.PreparePlanUsage(a.id, kind)
		base, cancel := context.WithCancel(context.Background())
		a.cancel = cancel
		cmds = append(cmds, m.clientIOCommand(base, func(ctx context.Context) tea.Msg {
			defer cancel()
			data, err := read(ctx)
			return headerUsageResult{account: a, usage: data, failed: err != nil}
		}))
	}
	start(u.selected)
	if open || m.usageOnRail() {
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
		m.showHeaderUsage(a, msg.usage, msg.failed)
		return m.continueHeaderUsage()
	}
	return nil
}

// showHeaderUsage also takes the editor's successful refresh, without
// sending another request. A cached reply keeps its original read time.
func (m *App) showHeaderUsage(a *usageAccount, usage accounting.PlanUsage, failed bool) {
	if !failed && usage.ReadAt.Before(a.reported) {
		return
	}
	a.read = time.Now()
	a.next = a.read.Add(accounting.PlanPollInterval)
	if !failed && !usage.ReadAt.IsZero() {
		a.reported = usage.ReadAt
		next := usage.ReadAt.Add(accounting.PlanPollInterval)
		if change := usage.NextChange(); !change.IsZero() && change.Before(next) {
			next = change
		}
		// The core may be on a different clock. Bound the scheduling
		// interval at both ends, including when a reset is already due.
		delay := min(accounting.PlanPollInterval, max(accounting.PlanReadFloor, next.Sub(a.read)))
		a.next = a.read.Add(delay)
	}
	if u := &m.errand.usage; a == u.selected || m.usageOnRail() && a.next.Before(u.next) {
		u.next = a.next
	}
	a.remaining, a.detail = usageSummary(usage, failed)
	if !failed {
		a.plan = usage
	}
	m.errand.usage.skipSilent()
	m.activity.agents.known = false
	m.refreshUsageMenu()
	m.forceFrame()
}

// skipSilent shows the next account below Errand while the person pinned none
// and the service of the shown one tells nothing.
func (u *headerUsage) skipSilent() {
	if u.pinned != "" || u.selected == nil || u.selected.read.IsZero() || u.selected.remaining >= 0 {
		return
	}
	for _, a := range u.accounts {
		if a.supported && (a.read.IsZero() || a.remaining >= 0) {
			u.selected, u.next = a, a.next
			return
		}
	}
}

func usageSummary(data accounting.PlanUsage, failed bool) (int, string) {
	if failed {
		return -1, usageUnavailable
	}
	left := -1
	var values []string
	add := func(name string, n int) {
		n = max(0, min(100, n))
		if left < 0 || n < left {
			left = n
		}
		// Keep the window name and percent sign fixed from 0 to 100.
		values = append(values, fmt.Sprintf("%s %3d%%", name, n))
	}
	for _, w := range data.Windows {
		add(settingsui.PlanWindowName(w.Minutes), 100-w.UsedPercent)
	}
	if data.Monthly != nil && data.Monthly.RemainingPercent >= 0 {
		add("Monthly", data.Monthly.RemainingPercent)
	}
	if data.LimitReached || data.SpendReached || data.AllowedKnown && !data.Allowed {
		return 0, "Limit reached"
	}
	for _, meter := range data.Meters {
		if meter.UsedPercent != nil {
			add(rendering.SanitizeForTerminal(meter.Name), int(max(0, 100-*meter.UsedPercent)))
		}
	}
	if left < 0 {
		// Prefer a reported balance to session counts. Never draw a percentage
		// from a balance unless the service also supplies the limit.
		for _, meter := range data.Meters {
			if meter.Remaining != "" {
				return -1, rendering.SanitizeForTerminal(settingsui.PlanAmount(meter.Remaining, meter.Unit) + " left")
			}
		}
		for _, meter := range data.Meters {
			if meter.Used != "" && meter.Unit != "tokens" {
				return -1, rendering.SanitizeForTerminal(meter.Name + " " + settingsui.PlanMeterValue(meter))
			}
		}
		if len(data.Meters) > 0 {
			return -1, rendering.SanitizeForTerminal(data.Meters[0].Name + " " + settingsui.PlanMeterValue(data.Meters[0]))
		}
		if data.Credits != nil {
			if data.Credits.Unlimited {
				return -1, "Unlimited"
			}
			if data.Credits.Balance != "" {
				return -1, rendering.SanitizeForTerminal(data.Credits.Balance) + " credits"
			}
		}
		return -1, usageNotReported
	}
	return left, strings.Join(values, " · ") + " left"
}

func (m *App) usageSection() ui.ContextMenuSection {
	u := &m.errand.usage
	section := ui.ContextMenuSection{SectionLabel: usageSectionLabel}
	nerd := m.rootHost.Tokens().NerdFont()
	pin, pinned := ui.PinIcon.ForFont(nerd), ui.PinnedIcon.ForFont(nerd)
	// Reserve the wider action even before the first account is pinned.
	markWidth := max(rendering.VisibleWidth(pin), rendering.VisibleWidth(pinned))
	width, _ := m.contextMenuSize(ui.ContextMenuMaxWidth, m.height)
	room := width - 11 - markWidth
	for _, a := range u.accounts {
		mark := pin
		if a.id == u.pinned {
			mark = pinned
		}
		mark += strings.Repeat(" ", markWidth-rendering.VisibleWidth(mark))
		name, detail := a.name, a.detail
		// Keep the limiting percentage visible beside long account labels.
		if m.width > 0 {
			if a.remaining >= 0 && rendering.VisibleWidth(name)+rendering.VisibleWidth(detail) > room {
				detail = fmt.Sprintf("%d%% left", a.remaining)
			}
			name = rendering.TruncateMiddleVisual(name, max(4, room-rendering.VisibleWidth(detail)), "…")
		}
		tone := ui.ColorFg
		if a == u.selected {
			tone = ui.ColorAccent // the line below Errand shows this account
		}
		section.Items = append(section.Items, ui.ContextMenuItem{ID: "usage/" + a.id, Mark: mark, MarkTone: tone, Label: name, Detail: detail, Action: func() {
			edit := setting.Edit{Path: []string{"ui", "usage_account"}}
			notice := "The first account now shows below Errand."
			if a.id != u.pinned {
				edit.After, _ = json.Marshal(a.id)
				notice = "Pinned " + a.name + " below Errand."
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
		_, _, frame := m.contextMenuLevel(0)
		if frame == nil {
			return
		}
		ui.SyncContextMenuCursor(frame, menu)
		menu.Sections[i] = m.usageSection()
		menu.Build()
		ui.RefreshContextMenu(frame)
		w, h := frame.Measure(m.width, m.height)
		m.fitRootMenu(menu, w, h)
		return
	}
}
