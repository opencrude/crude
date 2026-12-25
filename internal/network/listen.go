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
		_, adapter := InterfaceName(host)
		if !adapter && host != AutomaticHost && host != "" {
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
		if seen[host] {
			return errors.New("remote_listen_address repeats an interface")
		}
		seen[host] = true
	}
	return nil
}

// AutomaticInterface avoids tunnels and virtual bridges. They remain explicit
// options for machines that intentionally use an overlay or a VM network.
func AutomaticInterface(interfaces []RemoteInterface) (RemoteInterface, bool) {
	for _, item := range interfaces {
		if !item.Tunnel && !item.Virtual {
			return item, true
		}
	}
	return RemoteInterface{}, false
}

// ResolveListen returns only concrete binds for a validated preference. A
// missing adapter never broadens access to a wildcard or a different adapter.
func ResolveListen(raw string, interfaces []RemoteInterface) ([]string, error) {
	var addresses []string
	var offline string
	for _, address := range ListenChoices(raw) {
		host, port, _ := net.SplitHostPort(address)
		if host == AutomaticHost {
			best, ok := AutomaticInterface(interfaces)
			if !ok {
				return nil, errors.New("no local network found. Connect to Wi-Fi or choose an interface")
			}
			address = net.JoinHostPort(best.Address, port)
		} else if name, ok := InterfaceName(host); ok {
			var ip string
			for _, item := range interfaces {
				if item.Name == name {
					ip = item.Address
					break
				}
			}
			if ip == "" {
				offline = name
				continue
			}
			address = net.JoinHostPort(ip, port)
		}
		addresses = append(addresses, address)
	}
	if len(addresses) == 0 {
		return nil, fmt.Errorf("%s is offline. Reconnect it or choose another interface", offline)
	}
	return addresses, nil
}
