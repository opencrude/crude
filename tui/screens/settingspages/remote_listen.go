package settingspages

import (
	"net"
	"slices"
	"strings"

	"crude/internal/network"
	"crude/tui/ui"
	"crude/types/setting"
)

func remoteListenPort(address string) string {
	first, _, _ := strings.Cut(address, ",")
	_, port, err := net.SplitHostPort(first)
	if err != nil || network.ValidateListenAddress(net.JoinHostPort("127.0.0.1", port)) != nil {
		_, port, _ = net.SplitHostPort(network.DefaultSettings().RemoteListenAddress)
	}
	return port
}

// The address field owns the saved preference. The version control projects
// that same value, so a change of scope and family is always one save.
func remoteScope(address string) (string, string) {
	first, _, _ := strings.Cut(address, ",")
	host, _, err := net.SplitHostPort(first)
	if err != nil {
		return "custom", ""
	}
	return network.ListenHost(host)
}

func syncRemoteListen(listen, version *ui.FieldState, interfaces []network.RemoteInterface) {
	address := listen.Value.String()
	scope, family := remoteScope(address)
	_, named := network.InterfaceName(scope)
	dynamic := named || scope == network.AutomaticHost
	version.Disabled = !dynamic && scope != "127.0.0.1" && scope != "0.0.0.0"
	version.Options = []ui.FormOption{{ID: network.IPv4, Label: "IPv4"}, {ID: network.IPv6, Label: "IPv6"}, {ID: network.BothFamilies, Label: "Both"}}
	if dynamic || version.Disabled {
		version.Options = append([]ui.FormOption{{ID: "", Label: "Auto"}}, version.Options...)
	}
	_, initial := remoteScope(listen.Initial.String())
	version.Initial, version.Value = ui.StringValue(initial), ui.StringValue(family)
	version.Dirty = !version.Value.Equal(version.Initial)
	listen.Options = remoteListenOptions(address, interfaces)
}

func remoteListenOptions(address string, interfaces []network.RemoteInterface) []ui.FormOption {
	port := remoteListenPort(address)
	scope, family := remoteScope(address)
	// Moving from the default local socket to a named network should also
	// work on IPv6-only networks. Do not pin a previously automatic choice.
	if family == network.IPv4 && (scope == "127.0.0.1" || scope == "0.0.0.0") {
		family = ""
	}
	option := func(scope, label, detail string) ui.FormOption {
		host := network.FamilyHost(scope, family)
		o := ui.FormOption{ID: net.JoinHostPort(host, port), Label: label, Detail: detail}
		if scope == "127.0.0.1" || scope == "0.0.0.0" {
			switch family {
			case network.BothFamilies:
				o.CompactDetail = "Both"
			case network.IPv6:
				o.CompactDetail = "IPv6"
			default:
				o.CompactDetail = "IPv4"
			}
		}
		return o
	}
	local, all := "127.0.0.1", "0.0.0.0"
	switch family {
	case network.IPv6:
		local, all = "::1", "::"
	case network.BothFamilies:
		local, all = "127.0.0.1 · ::1", "0.0.0.0 · ::"
	}
	automatic := option(network.AutomaticHost, "Automatic", "No local network")
	if best := network.InterfaceAddresses(interfaces, network.AutomaticHost, family); len(best) > 0 {
		automatic.Detail = best[0].Name + " · " + best[0].Address
		automatic.CompactDetail = best[0].Name
	}
	options := []ui.FormOption{option("127.0.0.1", "Only this computer", local), automatic}
	// The inventory is ranked by address, not grouped by adapter. Keep
	// the order of first appearance and put each adapter in the list once.
	type addresses struct{ v4, v6 string }
	byName := make(map[string]addresses)
	for _, item := range interfaces {
		pair := byName[item.Name]
		if network.AddressFamily(item.Address) == network.IPv6 {
			pair.v6 = item.Address
		} else {
			pair.v4 = item.Address
		}
		byName[item.Name] = pair
	}
	for _, item := range interfaces {
		pair, ok := byName[item.Name]
		if !ok {
			continue
		}
		delete(byName, item.Name)
		adapter := option(network.InterfaceHost(item.Name), item.Name, "")
		switch {
		case family == network.IPv4 && pair.v4 == "" || family == network.IPv6 && pair.v6 == "":
			adapter.Detail = "No IPv" + family
		case family == network.IPv6 || pair.v4 == "":
			adapter.Detail = pair.v6
			adapter.CompactDetail = "IPv6"
		case family != network.IPv4 && pair.v6 != "":
			adapter.Detail = pair.v4 + " · IPv6"
			adapter.CompactDetail = "IPv4 + IPv6"
		default:
			adapter.Detail = pair.v4
			adapter.CompactDetail = pair.v4
		}
		if item.Tunnel {
			adapter.Detail = "Tunnel · " + adapter.Detail
		} else if item.Virtual {
			adapter.Detail = "Virtual · " + adapter.Detail
		}
		options = append(options, adapter)
	}
	options = append(options, option("0.0.0.0", "All interfaces", all))
	for _, choice := range network.ListenChoices(address) {
		if slices.ContainsFunc(options, func(o ui.FormOption) bool { return o.ID == choice }) {
			continue
		}
		base, _ := remoteScope(choice)
		if name, ok := network.InterfaceName(base); ok {
			options = append(options, ui.FormOption{ID: choice, Label: name, Detail: "Offline"})
		} else {
			options = append(options, ui.FormOption{ID: choice, Label: choice})
		}
	}
	return options
}

func remoteListenField(address string) *ui.FieldState {
	value := ui.StringsValue(network.ListenChoices(address))
	return &ui.FieldState{ID: fieldRemoteListen, Label: "Reachable from", Type: ui.FieldMultiSelect, Value: value, Initial: value,
		Description:      "Choose one or more interfaces. The first online choice sets the pairing address.",
		AllowCustomValue: true, FilterPlaceholder: "Search or enter host:port",
		Validator: func(value ui.FieldValue) []string {
			if network.ValidateListenAddress(value.String()) != nil {
				return []string{"Choose an interface or enter a host and port, such as 192.168.1.5:7340."}
			}
			return nil
		},
	}
}

// An interface toggles independently. A preset or a typed host replaces the
// selection. Removing the last choice returns to loopback, never a wildcard.
func (m *Model) changeRemoteListen(id string) {
	field := m.fieldAt(catNetworkRemoteAccess, fieldRemoteListen)
	version := m.fieldAt(catNetworkRemoteAccess, fieldRemoteFamily)
	if id == fieldRemoteFamily {
		choices := network.ListenChoices(field.Value.String())
		port := remoteListenPort(field.Value.String())
		for i, choice := range choices {
			scope, _ := remoteScope(choice)
			choices[i] = net.JoinHostPort(network.FamilyHost(scope, version.Value.String()), port)
		}
		field.Value = ui.StringsValue(choices)
	} else {
		values := field.Value.Strings()
		if values == nil && field.Value.String() != "" {
			values = network.ListenChoices(field.Value.String())
		}
		if len(values) == 0 {
			values = []string{field.Options[0].ID}
		}
		last := values[len(values)-1]
		isInterface := func(id string) bool {
			host, _ := remoteScope(id)
			_, ok := network.InterfaceName(host)
			return ok
		}
		if isInterface(last) {
			values = slices.DeleteFunc(slices.Clone(values), func(id string) bool { return !isInterface(id) })
		} else {
			values = []string{last}
		}
		field.Value = ui.StringsValue(values)
	}
	field.Dirty = !field.Value.Equal(field.Initial)
	syncRemoteListen(field, version, m.remoteAccess.view.Interfaces)
	field.Validate()
}

// adoptListenPort shows the port that the host took when the usual one was in
// use. A later edit of the page then keeps it.
func (m *Model) adoptListenPort(stored string) {
	field := m.fieldAt(catNetworkRemoteAccess, fieldRemoteListen)
	if field == nil || m.Scope() != setting.ScopeApplication {
		return
	}
	shown := field.Value.String()
	if shown == stored || network.WithListenPort(shown, network.ListenPort(stored)) != network.WithListenPort(stored, network.ListenPort(stored)) {
		return
	}
	value := ui.StringsValue(network.ListenChoices(stored))
	field.Value, field.Initial, field.Dirty = value, value, false
	syncRemoteListen(field, m.fieldAt(catNetworkRemoteAccess, fieldRemoteFamily), m.remoteAccess.view.Interfaces)
	m.collectedBase.Network.RemoteListenAddress = stored
	m.preferencesBase = m.preferenceBytes()
}
