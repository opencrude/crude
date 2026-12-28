package settingspages

import (
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/internal/network"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/usertext"
)

// The Proxy page asks for a proxy in the parts that people know: its type,
// address, user name and password. It shows only the rows that the choice
// needs. A workspace can use the application's proxy or its own.
const (
	fieldProxyMode     = "network-proxy-mode"
	fieldProxyInUse    = "network-proxy-in-use"
	fieldProxyType     = "network-proxy-type"
	fieldProxyAddress  = "network-proxy-address"
	fieldProxyUser     = "network-proxy-user"
	fieldProxyPassword = "network-proxy-password"
	fieldProxyLookup   = "network-proxy-lookup"
	fieldNoProxy       = "network-no-proxy"
	fieldProxyPrograms = "network-proxy-programs"
	fieldProxyCalls    = "network-proxy-calls"
	fieldProxyCheck    = "network-proxy-check"

	proxyInherited = "application"
	lookupByProxy  = "proxy"
	lookupHere     = "here"

	actionProxyCheck = "settings.proxy.check"
)

var proxyTypes = []ui.FormOption{{ID: "http", Label: "HTTP"}, {ID: "https", Label: "HTTPS"}, {ID: "socks5", Label: "SOCKS5"}, {ID: "socks4", Label: "SOCKS4"}}

// proxyDraft is the page's working copy. It keeps the address while another
// choice is selected, so a person can go back to it.
type proxyDraft struct {
	mode     string // proxyInherited or a network.ProxyMode constant
	kind     string
	address  string
	user     string
	password string
	noProxy  string
	localDNS bool
	direct   bool // programs connect directly
	calls    bool // ChatGPT voice connects directly
	check    proxyCheck
}

// proxyCheck is the state of the Test button.
type proxyCheck struct {
	generation uint64
	running    bool
	problem    string
	result     network.CheckResult
}

// ProxyCheckRequestMsg asks the shell to try a proxy. No Proxy tries the
// application's.
type ProxyCheckRequestMsg struct {
	Target     *Model
	Generation uint64
	Scope      setting.Scope
	Proxy      *network.Proxy
}

// String hides the password from logs and %v output.
func (ProxyCheckRequestMsg) String() string { return "[proxy check redacted]" }

// GoString hides the password from %#v output.
func (v ProxyCheckRequestMsg) GoString() string { return v.String() }

// ProxyCheckResultMsg says how the try ended.
type ProxyCheckResultMsg struct {
	Target     *Model
	Generation uint64
	Result     network.CheckResult
	Err        error
}

func newProxyDraft(stored network.Proxy, scope setting.Scope) proxyDraft {
	draft := proxyDraft{mode: stored.Mode, kind: "http", noProxy: stored.NoProxy, localDNS: stored.LocalDNS, direct: stored.DirectPrograms, calls: stored.DirectCalls}
	if draft.mode == "" {
		draft.mode = network.ProxyModeEnvironment
		if scope == setting.ScopeWorkspace {
			draft.mode = proxyInherited
		}
	}
	if stored.URL != "" {
		draft.setURL(stored.URL)
	} else if stored.Mode != network.ProxyModeCustom && draft.noProxy == "" {
		draft.noProxy = network.DefaultNoProxy
	}
	return draft
}

// setURL splits a complete URL into the rows.
func (d *proxyDraft) setURL(raw string) bool {
	address, err := network.ParseProxyAddress(raw)
	if err != nil {
		d.address = strings.TrimSpace(raw)
		return false
	}
	d.kind = address.Scheme
	if strings.HasPrefix(d.kind, "socks") {
		d.kind = d.kind[:len("socks5")]
	}
	d.address, d.user, d.password = address.Host, address.User, address.Password
	return true
}

// complete reports a whole URL in the address row. A person who types one
// leaves it there until the next row; a pasted one is split at once.
func (d *proxyDraft) complete() bool { return strings.Contains(d.address, "://") }

// split moves the parts of a whole URL to their rows.
func (d *proxyDraft) split() bool { return d.complete() && d.setURL(d.address) }

// url joins the rows. An address that cannot be read stays as it is, so
// validation refuses it.
func (d *proxyDraft) url() string {
	if d.address == "" {
		return ""
	}
	if d.complete() {
		whole := *d
		if !whole.split() {
			return d.address
		}
		return whole.url()
	}
	address, err := network.ParseProxyAddress(d.kind + "://" + d.address)
	if err != nil {
		return d.address
	}
	address.User, address.Password = d.user, d.password
	if d.kind == "socks4" {
		address.Password = ""
	}
	return address.String()
}

// stored is the choice as the settings hold it.
func (d *proxyDraft) stored() network.Proxy {
	if whole := *d; whole.split() {
		return whole.stored()
	}
	choice := network.Proxy{Mode: d.mode, URL: d.url(), DirectPrograms: d.direct, DirectCalls: d.calls}
	if d.mode == proxyInherited {
		choice.Mode = ""
	}
	if strings.HasPrefix(d.kind, "socks") {
		choice.LocalDNS = d.localDNS
	}
	// Without an address there is nothing to go around. The system's own
	// NO_PROXY then stays in force.
	if d.mode == network.ProxyModeCustom || d.address != "" && d.mode != network.ProxyModeEnvironment {
		choice.NoProxy = strings.TrimSpace(d.noProxy)
	}
	return choice
}

func (m *Model) buildProxyForm() *ui.FormModel {
	d := &m.proxy
	workspace := m.Scope() == setting.ScopeWorkspace
	options := []ui.FormOption{
		{ID: network.ProxyModeCustom, Label: "My proxy"},
		{ID: network.ProxyModeDirect, Label: "No proxy"},
		{ID: network.ProxyModeEnvironment, Label: "From the system"},
	}
	description := "From the system uses HTTP_PROXY, HTTPS_PROXY and NO_PROXY. A workspace can have its own proxy."
	if workspace {
		options = append([]ui.FormOption{{ID: proxyInherited, Label: "Same as application"}}, options...)
		description = "Your choice here is for this workspace only. From the system uses HTTP_PROXY, HTTPS_PROXY and NO_PROXY."
	}
	fields := []*ui.FieldState{ui.SegmentedFieldState(fieldProxyMode, "Connect with", options, d.mode, description)}
	if d.mode == proxyInherited {
		fields = append(fields, ui.ReadOnlyFieldState(fieldProxyInUse, "In use", describeProxy(m.appDefaults.Network.Proxy()), "Change it in Application settings."))
	}
	if d.mode == network.ProxyModeCustom {
		fields = append(fields, m.proxyServerFields()...)
	}
	if d.mode != proxyInherited {
		programs := ui.BoolFieldState(fieldProxyPrograms, "Also for programs", !d.direct,
			"For terminals, agent commands, Git and MCP servers. Agents such as Codex always use it. Your browser and Git over SSH never do.")
		if d.direct && d.mode == network.ProxyModeCustom {
			programs.Description, programs.DescriptionImportant = "Risk: programs show your real address.", true
			programs.DescriptionRisk = true
		}
		fields = append(fields, programs)
	}
	if d.mode == network.ProxyModeCustom || d.mode == network.ProxyModeEnvironment {
		calls := ui.BoolFieldState(fieldProxyCalls, "ChatGPT voice without the proxy", d.calls,
			"A proxy cannot carry ChatGPT voice. Other voice services use the proxy.")
		if d.calls {
			calls.Description = "Risk: ChatGPT voice sees your real address. The service can block your account."
			calls.DescriptionImportant, calls.DescriptionRisk = true, true
		}
		fields = append(fields, calls)
	}
	check := ui.ActionFieldState(fieldProxyCheck, "Test", actionProxyCheck, "")
	d.check.describe(check)
	return formModel(append(fields, check)...)
}

func (m *Model) proxyServerFields() []*ui.FieldState {
	d := &m.proxy
	address := ui.TextFieldState(fieldProxyAddress, "Address", d.address, "The server and its port. You can also paste a complete address, such as socks5://name:password@server:1080.")
	address.Placeholder = "127.0.0.1:1080"
	address.Validator = func(value ui.FieldValue) []string {
		if text := strings.TrimSpace(value.String()); text != "" && !validProxyAddress(d.kind, text) {
			return []string{"Enter the server and its port, for example 127.0.0.1:1080."}
		}
		return nil
	}
	address.OnLeave = func() {
		if m.proxy.split() {
			m.rebuildProxyForm()
		}
	}
	user := ui.TextFieldState(fieldProxyUser, "User name", d.user, "")
	user.Placeholder = "Not needed for most local proxies"
	password := ui.PasswordFieldState(fieldProxyPassword, "Password", d.password, "")
	password.Validator = func(value ui.FieldValue) []string {
		if value.String() != "" && m.value(catNetworkProxy, fieldProxyUser) == "" {
			return []string{"Enter the user name too."}
		}
		return nil
	}
	fields := []*ui.FieldState{ui.SegmentedFieldState(fieldProxyType, "Type", proxyTypes, d.kind, ""), address, user}
	if d.kind != "socks4" {
		fields = append(fields, password)
	}
	if strings.HasPrefix(d.kind, "socks") {
		current := lookupByProxy
		if d.localDNS {
			current = lookupHere
		}
		lookup := ui.SegmentedFieldState(fieldProxyLookup, "Name lookup", []ui.FormOption{
			{ID: lookupByProxy, Label: "By the proxy"}, {ID: lookupHere, Label: "On this computer"},
		}, current, "By the proxy keeps the addresses that you use away from your own DNS server.")
		if d.localDNS {
			lookup.Description = "Risk: this leaks your DNS. A service can block your account."
			lookup.DescriptionImportant, lookup.DescriptionRisk = true, true
		}
		fields = append(fields, lookup)
	}
	noProxy := ui.TextAreaFieldState(fieldNoProxy, "Connect directly to", d.noProxy, "Servers, domains and IP addresses that do not use the proxy, with commas between them.")
	noProxy.Rows = 2
	noProxy.Validator = func(value ui.FieldValue) []string {
		if (network.Proxy{Mode: network.ProxyModeDirect, NoProxy: value.String()}).Validate() != nil {
			return []string{"Enter servers, domains or IP addresses with commas between them, for example localhost, .example.com, 10.0.0.0/8."}
		}
		return nil
	}
	return append(fields, noProxy)
}

func validProxyAddress(kind, text string) bool {
	if !strings.Contains(text, "://") {
		text = kind + "://" + text
	}
	address, err := url.Parse(text)
	if err != nil || address.Hostname() == "" || address.Port() == "" {
		return false
	}
	_, err = network.ParseProxyAddress(text)
	return err == nil
}

// describeProxy is a choice in one line, without its password.
func describeProxy(choice network.Proxy) string {
	switch choice.Mode {
	case network.ProxyModeDirect:
		return "No proxy"
	case network.ProxyModeCustom:
		draft := newProxyDraft(choice, setting.ScopeApplication)
		return strings.ToUpper(draft.kind) + " · " + draft.address
	}
	return "From the system"
}

func (c proxyCheck) describe(field *ui.FieldState) {
	field.Label, field.Disabled, field.Errors = "Test", c.running, nil
	field.Description, field.DescriptionImportant = "Try to reach the server of the main agent.", false
	switch {
	case c.running:
		field.Label = "Testing…"
	case c.problem != "":
		field.Errors = []string{c.problem}
	case c.result.Host != "":
		way := "without a proxy"
		if c.result.Proxy != "" {
			way = "through " + c.result.Proxy
		}
		field.Description = "It works. " + c.result.Host + " answered " + way + " in " + c.result.Took.Round(time.Millisecond).String() + "."
		field.DescriptionImportant = true
	}
}

// storeProxyForm copies the rows that the page shows into the draft.
func (m *Model) storeProxyForm() {
	if m.fieldAt(catNetworkProxy, fieldProxyMode) == nil {
		return
	}
	d := &m.proxy
	d.mode = m.value(catNetworkProxy, fieldProxyMode)
	read := func(id string, into *string) {
		if m.fieldAt(catNetworkProxy, id) != nil {
			*into = strings.TrimSpace(m.value(catNetworkProxy, id))
		}
	}
	read(fieldProxyType, &d.kind)
	read(fieldProxyAddress, &d.address)
	read(fieldProxyUser, &d.user)
	read(fieldNoProxy, &d.noProxy)
	if m.fieldAt(catNetworkProxy, fieldProxyPassword) != nil {
		d.password = m.value(catNetworkProxy, fieldProxyPassword) // spaces can belong to it
	}
	if m.fieldAt(catNetworkProxy, fieldProxyLookup) != nil {
		d.localDNS = m.value(catNetworkProxy, fieldProxyLookup) == lookupHere
	}
	if m.fieldAt(catNetworkProxy, fieldProxyPrograms) != nil {
		d.direct = m.value(catNetworkProxy, fieldProxyPrograms) != "on"
	}
	if m.fieldAt(catNetworkProxy, fieldProxyCalls) != nil {
		d.calls = m.value(catNetworkProxy, fieldProxyCalls) == "on"
	}
}

// changeProxy follows an edit: a pasted address fills the other rows, and a
// choice shows the rows that it needs.
func (m *Model) changeProxy(fieldID string) {
	before, typed := m.proxy.url(), m.proxy.address
	m.storeProxyForm()
	rebuild := false
	if (fieldID == fieldProxyType || fieldID == fieldProxyAddress) && m.proxy.password == setting.StoredSecret && !setting.KeepsProxyPassword(before, m.proxy.url()) {
		// The core does not give the stored password to this server. Ask for
		// it again now, not with an error later.
		m.proxy.password = ""
		if field := m.fieldAt(catNetworkProxy, fieldProxyPassword); field != nil {
			field.Value, field.Dirty = ui.StringValue(""), true
		}
	}
	switch fieldID {
	case fieldProxyMode, fieldProxyType, fieldProxyLookup, fieldProxyPrograms, fieldProxyCalls:
		rebuild = true
	case fieldProxyAddress:
		// One key adds one letter. More letters at once are a paste.
		if utf8.RuneCountInString(m.proxy.address) > utf8.RuneCountInString(typed)+1 {
			rebuild = m.proxy.split()
		}
	}
	m.proxy.check = proxyCheck{generation: m.proxy.check.generation}
	if rebuild {
		m.rebuildProxyForm()
	} else if field := m.fieldAt(catNetworkProxy, fieldProxyCheck); field != nil {
		m.proxy.check.describe(field)
	}
}

func (m *Model) rebuildProxyForm() {
	if len(m.categories) <= catNetworkProxy {
		return
	}
	m.categories[catNetworkProxy].Form = m.buildProxyForm()
	m.bindForm(catNetworkProxy)
}

// proxyNeedsAddress reports a proxy without an address. It is not an error of
// the person: they are still filling in the page.
func (m *Model) proxyNeedsAddress() bool {
	return m.proxy.mode == network.ProxyModeCustom && m.proxy.address == ""
}

// checkProxy starts the test of the choice on the page, saved or not.
func (m *Model) checkProxy() tea.Cmd {
	m.storeProxyForm()
	check := &m.proxy.check
	if check.running {
		return nil
	}
	*check = proxyCheck{generation: check.generation + 1, running: true}
	message := ProxyCheckRequestMsg{Target: m, Generation: check.generation, Scope: m.Scope()}
	if m.proxy.mode != proxyInherited {
		choice := m.proxy.stored()
		message.Proxy = &choice
	}
	if m.proxyNeedsAddress() {
		check.running, check.problem = false, "Enter the address of the proxy first."
	}
	running := check.running
	if field := m.fieldAt(catNetworkProxy, fieldProxyCheck); field != nil {
		check.describe(field)
	}
	if !running {
		return nil
	}
	return func() tea.Msg { return message }
}

func (m *Model) applyProxyCheck(msg ProxyCheckResultMsg) {
	check := &m.proxy.check
	if !check.running || msg.Generation != check.generation {
		return
	}
	check.running, check.result = false, msg.Result
	if msg.Err != nil {
		check.result = network.CheckResult{}
		check.problem = usertext.ReasonOr(msg.Err, "The test did not finish. Try again.")
	}
	if field := m.fieldAt(catNetworkProxy, fieldProxyCheck); field != nil {
		check.describe(field)
	}
}
