package network

import (
	"net"
	"net/netip"
	"slices"
	"testing"
)

func TestPairingInterfaceRanking(t *testing.T) {
	active := net.FlagUp | net.FlagRunning
	adapter := func(name, addr string, kind adapterKind, flags net.Flags) candidate {
		return candidate{net.Interface{Name: name, Flags: flags}, kind, netip.MustParsePrefix(addr)}
	}
	choices := []candidate{
		adapter("Invisible", "10.20.0.2/24", tunnelAdapter, active),
		adapter("Private", "10.10.0.2/32", unknownAdapter, active|net.FlagPointToPoint),
		adapter("docker0", "172.17.0.1/16", unknownAdapter, active),
		adapter("Ethernet", "192.168.3.8/24", virtualAdapter, active),
		adapter("Wi-Fi", "192.168.1.12/24", physicalAdapter, active),
		adapter("Wi-Fi", "2001:db8::1/64", physicalAdapter, active),
		adapter("Down", "192.168.1.4/24", physicalAdapter, 0),
		adapter("lo", "127.0.0.1/8", physicalAdapter, active),
		adapter("link", "fe80::a/64", physicalAdapter, active),
		adapter("local", "169.254.1.3/16", physicalAdapter, active),
	}
	for _, route := range []string{"10.20.0.2", "10.10.0.2", "192.168.3.8"} {
		got := rankInterfaces(choices, netip.MustParseAddr(route), netip.MustParseAddr("2001:db8::1"))
		if len(got) != 6 || got[1].Address != "2001:db8::1" || got[0].Name != "Wi-Fi" || got[0].Address != "192.168.1.12" {
			t.Fatalf("route %s: %+v", route, got)
		}
		if len(InterfaceAddresses(got[2:], AutomaticHost, "")) != 0 {
			t.Fatal("automatic bind used a tunnel or bridge")
		}
		slices.Reverse(choices)
	}
	public := adapter("eth0", "203.0.113.1/24", unknownAdapter, active)
	bridge := adapter("docker0", "172.17.0.1/16", unknownAdapter, active)
	if got := rankInterfaces([]candidate{bridge, public}, public.prefix.Addr(), netip.Addr{}); got[0].Name != "eth0" {
		t.Fatal(got)
	}
}

func TestRemoteListenSelectionsTrackAddresses(t *testing.T) {
	interfaces := []RemoteInterface{{Name: "Office: Wi-Fi, 2", Address: "192.168.1.3"}, {Name: "en0", Address: "fd00::7"}}
	a, b := InterfaceHost(interfaces[0].Name)+":8443", InterfaceHost("en0")+":8443"
	raw := a + ", " + b
	if err := ValidateListenAddress(raw); err != nil {
		t.Fatal(err)
	}
	for _, ip := range []string{"192.168.1.3", "192.168.2.6"} {
		interfaces[0].Address = ip
		if got, err := ResolveListen(raw, interfaces); err != nil || !slices.Equal(got, []string{ip + ":8443", "[fd00::7]:8443"}) {
			t.Fatal(got, err)
		}
	}
	if got, err := ResolveListen(raw, interfaces[1:]); err != nil || !slices.Equal(got, []string{"[fd00::7]:8443"}) {
		t.Fatal(got, err)
	}
	if _, err := ResolveListen(a, interfaces[1:]); err == nil {
		t.Fatal("missing interface must not select another")
	}
	for _, invalid := range []string{a + "," + a, a + ",0.0.0.0:8443", a + ",[::]:8443", a + ",@lan:8443", a + ",192.168.1.2:4567", "@if/:1234", "@if/a%0D:1234", a + ","} {
		if ValidateListenAddress(invalid) == nil {
			t.Error(invalid)
		}
	}
}

func TestDualStackListen(t *testing.T) {
	inventory := []RemoteInterface{
		{Name: "Wi-Fi", Address: "192.168.1.12"}, {Name: "Office", Address: "10.1.0.4"},
		{Name: "Wi-Fi", Address: "fd00::7"}, {Name: "Tunnel", Address: "fd00::1", Tunnel: true},
	}
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{"@lan:7340", []string{"192.168.1.12:7340"}},
		{"@6/lan:7340", []string{"[fd00::7]:7340"}},
		{"@both/lan:7340", []string{"192.168.1.12:7340", "[fd00::7]:7340"}},
		{"@6/if/Wi-Fi:7340", []string{"[fd00::7]:7340"}},
		{"@both/if/Wi-Fi:7340, @both/if/Office:7340", []string{"192.168.1.12:7340", "[fd00::7]:7340", "10.1.0.4:7340"}},
		{"@4/if/Wi-Fi:7340", []string{"192.168.1.12:7340"}},
		{"[::]:7340", []string{"[::]:7340"}},
		{":7340", []string{"0.0.0.0:7340", "[::]:7340"}},
	} {
		if err := ValidateListenAddress(tc.raw); err != nil {
			t.Errorf("%s: %v", tc.raw, err)
			continue
		}
		if got, err := ResolveListen(tc.raw, inventory); err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, %v", tc.raw, got, err)
		}
	}
	for _, bad := range []string{"@6/if/Office:7340", "@4/if/Tunnel:7340"} {
		if _, err := ResolveListen(bad, inventory); err == nil {
			t.Errorf("fell back across families: %s", bad)
		}
	}
}

func TestDualWildcardPrefersIPv6LANToIPv4Tunnel(t *testing.T) {
	inventory := []RemoteInterface{{Name: "Wi-Fi", Address: "fd12::1"}, {Name: "Tunnel", Address: "10.1.1.1", Tunnel: true}}
	got, err := ResolveListen(":7340", inventory)
	if err != nil || !slices.Equal(got, []string{"[::]:7340", "0.0.0.0:7340"}) {
		t.Fatal(got, err)
	}
	if _, err := ResolveListen("@4/lan:7340", inventory); err == nil {
		t.Fatal("automatic IPv4 fell back to the VPN")
	}
	if got, err := ResolveListen("@both/lan:7340", inventory); err != nil || !slices.Equal(got, []string{"[fd12::1]:7340"}) {
		t.Fatal(got, err)
	}
}
