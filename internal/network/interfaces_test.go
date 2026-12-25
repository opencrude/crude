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
		if len(got) != 5 || got[0].Name != "Wi-Fi" || got[0].Address != "192.168.1.12" {
			t.Fatalf("route %s: %+v", route, got)
		}
		if _, ok := AutomaticInterface(got[1:]); ok {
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
