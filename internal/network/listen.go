package network

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// AutomaticHost selects a LAN at bind time, never an unspecified socket.
const AutomaticHost = "@lan"

// Address families for remote access. The empty family follows one best
// address, not every address available on the selected network.
const (
	IPv4         = "4"
	IPv6         = "6"
	BothFamilies = "both"
)

// AddressFamily returns the family of an IP literal, or empty for a name.
func AddressFamily(host string) string {
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return ""
	}
	if ip.Unmap().Is4() {
		return IPv4
	}
	return IPv6
}

// ListenHost separates a host's scope from the requested address family.
// Local and wildcard presets use their IPv4 spelling as a stable scope ID.
func ListenHost(host string) (scope, family string) {
	switch host {
	case "::1":
		return "127.0.0.1", IPv6
	case "@local":
		return "127.0.0.1", BothFamilies
	case "::":
		return "0.0.0.0", IPv6
	case "":
		return "0.0.0.0", BothFamilies
	}
	if prefix, rest, ok := strings.Cut(host, "/"); ok {
		switch prefix {
		case "@4", "@6", "@both":
			base := "@" + rest
			if base == AutomaticHost || strings.HasPrefix(base, "@if/") {
				return base, prefix[1:]
			}
		}
	}
	return host, AddressFamily(host)
}

// FamilyHost applies a family to a selectable scope. Fixed custom hosts
// retain their exact spelling and are never broadened to wildcard listeners.
func FamilyHost(scope, family string) string {
	switch scope {
	case "127.0.0.1":
		switch family {
		case IPv6:
			return "::1"
		case BothFamilies:
			return "@local"
		}
	case "0.0.0.0":
		switch family {
		case IPv6:
			return "::"
		case BothFamilies:
			return ""
		}
	default:
		if family != "" && (scope == AutomaticHost || strings.HasPrefix(scope, "@if/")) {
			return "@" + family + "/" + scope[1:]
		}
	}
	return scope
}

// InterfaceHost keeps the adapter name, not a transient address or OS index.
func InterfaceHost(name string) string { return "@if/" + url.QueryEscape(name) }

// InterfaceName decodes a saved adapter selection. Names may contain commas,
// spaces or colons, but must never inject terminal controls into a label.
func InterfaceName(host string) (string, bool) {
	encoded, ok := strings.CutPrefix(host, "@if/")
	if !ok {
		return "", false
	}
	name, err := url.QueryUnescape(encoded)
	return name, err == nil && validInterfaceName(name) && InterfaceHost(name) == host
}

func validInterfaceName(name string) bool {
	return name != "" && utf8.ValidString(name) && !strings.ContainsFunc(name, unicode.IsControl)
}

// ListenChoices splits the ordered, single-preference bind set. The first
// selection is the address used for the pairing link.
func ListenChoices(address string) []string {
	choices := strings.Split(address, ",")
	for i := range choices {
		choices[i] = strings.TrimSpace(choices[i])
	}
	return choices
}

// ListenPort is the port of a bind set, or "" when its parts do not share one.
func ListenPort(address string) string {
	port := ""
	for i, choice := range ListenChoices(address) {
		_, p, err := net.SplitHostPort(choice)
		if err != nil || i > 0 && p != port {
			return ""
		}
		port = p
	}
	return port
}

// WithListenPort is the same bind set on another port.
func WithListenPort(address, port string) string {
	choices := ListenChoices(address)
	for i, choice := range choices {
		if host, _, err := net.SplitHostPort(choice); err == nil {
			choices[i] = net.JoinHostPort(host, port)
		}
	}
	return strings.Join(choices, ", ")
}

// ValidateListenAddress validates a host:port or an ordered set of specific
// interfaces. Automatic and wildcard presets stand alone.
func ValidateListenAddress(raw string) error {
	choices := ListenChoices(raw)
	seen := make(map[string]bool)
	var port string
	for _, address := range choices {
		host, p, err := net.SplitHostPort(address)
		if err != nil {
			return errors.New("remote_listen_address must be a listen host:port")
		}
		if _, err := parsePort(p); err != nil || port != "" && p != port {
			return errors.New("remote_listen_address must use one port between 1 and 65535")
		}
		port = p
		scope, _ := ListenHost(host)
		_, adapter := InterfaceName(scope)
		if !adapter && scope != AutomaticHost && host != "@local" && host != "" {
			if _, err := canonicalHost(host); err != nil || strings.ContainsAny(host, "\x00\r\n /@") || len(host) > 253 {
				return errors.New("remote_listen_address must contain a valid listen host")
			}
		}
		if len(choices) > 1 && !adapter {
			ip, err := netip.ParseAddr(host)
			if err != nil || ip.Unmap().IsUnspecified() {
				return errors.New("remote_listen_address must name individual interfaces or IP addresses")
			}
			host = ip.Unmap().String()
		}
		if adapter {
			host = scope
		}
		if seen[host] {
			return errors.New("remote_listen_address repeats an interface")
		}
		seen[host] = true
	}
	return nil
}

// InterfaceAddresses returns the best compatible address, or one per family
// for Both. Automatic always stays on one LAN, even on a multi-homed host.
func InterfaceAddresses(interfaces []RemoteInterface, scope, family string) []RemoteInterface {
	name, named := InterfaceName(scope)
	var chosen []RemoteInterface
	for _, item := range interfaces {
		if family != "" && family != BothFamilies && AddressFamily(item.Address) != family {
			continue
		}
		if scope == AutomaticHost && (item.Virtual || item.Tunnel) {
			continue
		}
		if named && item.Name != name {
			continue
		}
		if !named && scope != AutomaticHost {
			continue
		}
		if len(chosen) > 0 && item.Name != chosen[0].Name {
			continue
		}
		chosen = append(chosen, item)
		if family != BothFamilies || len(chosen) == 2 {
			break
		}
	}
	return chosen
}

// ResolveListen returns only concrete binds for a validated preference. A
// missing adapter never broadens access to a wildcard or a different adapter.
func ResolveListen(raw string, interfaces []RemoteInterface) ([]string, error) {
	var addresses []string
	choices := ListenChoices(raw)
	for _, address := range choices {
		host, port, _ := net.SplitHostPort(address)
		scope, family := ListenHost(host)
		_, named := InterfaceName(scope)
		switch {
		case scope == AutomaticHost || named:
			for _, item := range InterfaceAddresses(interfaces, scope, family) {
				addresses = append(addresses, net.JoinHostPort(item.Address, port))
			}
		case host == "" || host == "@local":
			// Do not advertise a VPN's IPv4 address ahead of an IPv6 LAN.
			versions := [...]string{IPv4, IPv6}
			if host == "" && len(interfaces) > 0 && AddressFamily(interfaces[0].Address) == IPv6 {
				versions = [...]string{IPv6, IPv4}
			}
			for _, version := range versions {
				addresses = append(addresses, net.JoinHostPort(FamilyHost(scope, version), port))
			}
		default:
			addresses = append(addresses, address)
		}
	}
	if len(addresses) == 0 {
		host, _, _ := net.SplitHostPort(choices[0])
		_, family := ListenHost(host)
		if family == IPv4 || family == IPv6 {
			return nil, fmt.Errorf("no IPv%s address is available. Choose another interface or IP version", family)
		}
		return nil, errors.New("no local address is available. Reconnect or choose another interface")
	}
	return addresses, nil
}

// PairingHost picks a compatible address for a wildcard socket.
func PairingHost(interfaces []RemoteInterface, family string) string {
	for _, item := range interfaces {
		if AddressFamily(item.Address) == family {
			return item.Address
		}
	}
	return ""
}
