package network

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func namedProxy(t *testing.T, name string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, name) }))
	t.Cleanup(server.Close)
	return server.URL
}

func useApplicationProxy(t *testing.T, address string) {
	t.Helper()
	before := Current()
	t.Cleanup(func() { _ = ConfigureDefault(before) })
	settings := DefaultSettings()
	settings.SetProxy(Proxy{Mode: ProxyModeCustom, URL: address})
	if err := ConfigureDefault(settings); err != nil {
		t.Fatal(err)
	}
}

func answer(t *testing.T, client *http.Client) string {
	t.Helper()
	response, err := client.Get("http://service.invalid/")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return string(body)
}

// Two workspaces and the application work at the same time in one core. A
// change reaches clients that exist already.
func TestRouteChoosesTheProxyForEachRequest(t *testing.T) {
	useApplicationProxy(t, namedProxy(t, "application"))
	var first, second Route
	clients := []*http.Client{first.Client(time.Second), second.Client(time.Second), Application.Client(time.Second)}
	check := func(want ...string) {
		t.Helper()
		for i, client := range clients {
			if got := answer(t, client); got != want[i] {
				t.Fatalf("client %d used the proxy %q, want %q", i, got, want[i])
			}
		}
	}
	check("application", "application", "application")
	first.UseProxy(&Proxy{Mode: ProxyModeCustom, URL: namedProxy(t, "one")})
	second.UseProxy(&Proxy{Mode: ProxyModeCustom, URL: namedProxy(t, "two")})
	check("one", "two", "application")
	first.UseProxy(nil)
	useApplicationProxy(t, namedProxy(t, "changed"))
	check("changed", "two", "changed")
}

func TestRouteNeverFallsBack(t *testing.T) {
	useApplicationProxy(t, namedProxy(t, "application"))
	reached := false
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer server.Close()
	for name, choice := range map[string]Proxy{
		"unreachable": {Mode: ProxyModeCustom, URL: "http://127.0.0.1:1"},
		"no address":  {Mode: ProxyModeCustom},
		"not valid":   {Mode: "other"},
	} {
		var route Route
		route.UseProxy(&choice)
		if response, err := route.Client(time.Second).Get(server.URL); err == nil {
			response.Body.Close()
			t.Fatalf("%s: the request did not fail", name)
		}
		if _, err := route.Check(t.Context(), server.URL); err == nil {
			t.Fatalf("%s: the check did not fail", name)
		}
	}
	if reached {
		t.Fatal("a request went around the proxy")
	}
}

func TestRouteOfContext(t *testing.T) {
	var route Route
	if RouteOf(route.Context(context.Background())) != &route || RouteOf(context.Background()) != Application {
		t.Fatal("the context lost its route")
	}
	if RouteOf(Application.Context(route.Context(context.Background()))) != Application {
		t.Fatal("application work kept the workspace route")
	}
}

func TestProxyEnviron(t *testing.T) {
	base := []string{"PATH=/bin", "HTTP_PROXY=http://old:1", "no_proxy=old"}
	custom := Proxy{Mode: ProxyModeCustom, URL: "proxy.example:8080", NoProxy: "localhost, 10.0.0.0/8"}
	got := custom.Environ(base)
	for _, want := range []string{"PATH=/bin", "HTTP_PROXY=http://proxy.example:8080", "HTTPS_PROXY=http://proxy.example:8080", "ALL_PROXY=http://proxy.example:8080", "NO_PROXY=localhost,10.0.0.0/8"} {
		if !slices.Contains(got, want) {
			t.Fatalf("missing %s in %v", want, got)
		}
	}
	if strings.Contains(strings.Join(got, " "), "old") || !slices.Contains(base, "HTTP_PROXY=http://old:1") {
		t.Fatalf("old values stayed or the caller's list changed: %v", got)
	}
	custom.Mode = ProxyModeDirect
	if got := custom.Environ(base); !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Fatalf("no proxy = %v", got)
	}
	for _, same := range []Proxy{{Mode: ProxyModeEnvironment}, {Mode: ProxyModeCustom, URL: "proxy.example:1", DirectPrograms: true}} {
		if got := same.Environ(base); !slices.Equal(got, base) {
			t.Fatalf("%+v changed the environment: %v", same, got)
		}
	}
}

// A program must not look up names on this computer, and must not connect
// directly when the choice is not valid.
func TestProgramsNeverGoAroundTheProxy(t *testing.T) {
	for address, want := range map[string]string{
		"socks5://user:secret@proxy.example:1080": "socks5h://user:secret@proxy.example:1080",
		"socks4://proxy.example":                  "socks4a://proxy.example:1080",
		"":                                        blockedProxy, "ftp://proxy.example": blockedProxy,
	} {
		if got := (Proxy{Mode: ProxyModeCustom, URL: address}).Variables()["HTTPS_PROXY"]; got != want {
			t.Fatalf("%q gave programs %q, want %q", address, got, want)
		}
	}
	if got := (Proxy{Mode: ProxyModeCustom, URL: "socks5h://proxy.example", LocalDNS: true}).Variables()["ALL_PROXY"]; got != "socks5://proxy.example:1080" {
		t.Fatalf("accepted local lookup = %q", got)
	}
	t.Setenv("ALL_PROXY", "socks5://system.example:1080")
	system := Proxy{Mode: ProxyModeEnvironment}
	if got := system.Variables()["ALL_PROXY"]; got != "socks5h://system.example:1080" {
		t.Fatalf("the system's proxy looks up names here: %q", got)
	}
	if got := system.Environ([]string{"all_proxy=socks4://old:1", "NO_PROXY=a,b", "X=socks5://kept"}); !slices.Equal(got, []string{"all_proxy=socks4a://old:1", "NO_PROXY=a,b", "X=socks5://kept"}) {
		t.Fatalf("the system's environment = %v", got)
	}
	if got := (Proxy{Mode: "unreadable"}).Variables()["ALL_PROXY"]; got != blockedProxy {
		t.Fatalf("unreadable choice = %q", got)
	}
}

func TestCheckReportsTheProxy(t *testing.T) {
	address := namedProxy(t, "proxy")
	var route Route
	route.UseProxy(&Proxy{Mode: ProxyModeCustom, URL: address})
	if got, err := route.Check(t.Context(), "http://service.invalid"); err != nil || "http://"+got.Proxy != address || got.Host != "service.invalid" {
		t.Fatalf("check=%+v err=%v", got, err)
	}
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	route.UseProxy(&Proxy{Mode: ProxyModeDirect})
	if got, err := route.Check(t.Context(), server.URL); err != nil || got.Proxy != "" {
		t.Fatalf("direct: %+v err=%v", got, err)
	}
}

// startSOCKSProxy accepts every IP address. reply answers a request for a name
// with the code of RFC 1928.
func startSOCKSProxy(t *testing.T, reply func(name string) byte) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				head := make([]byte, 3)
				if _, err := io.ReadFull(conn, head); err != nil {
					return
				}
				_, _ = conn.Write([]byte{5, 0})
				request := make([]byte, 4)
				if _, err := io.ReadFull(conn, request); err != nil {
					return
				}
				code := byte(0)
				if request[3] == 3 {
					size := make([]byte, 1)
					if _, err := io.ReadFull(conn, size); err != nil {
						return
					}
					name := make([]byte, size[0])
					if _, err := io.ReadFull(conn, name); err != nil {
						return
					}
					code = reply(string(name))
				}
				_, _ = conn.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
				_, _ = io.Copy(io.Discard, conn)
			}()
		}
	}()
	return "socks5://" + listener.Addr().String()
}

func TestProxyWithoutNameLookupIsNamedAndNeverReplaced(t *testing.T) {
	address := startSOCKSProxy(t, func(string) byte { return 8 })
	var route Route
	route.UseProxy(&Proxy{Mode: ProxyModeCustom, URL: address})
	if _, err := route.Check(t.Context(), "https://service.invalid"); !errors.Is(err, ErrProxyNames) {
		t.Fatalf("the check said %v", err)
	}
	// A normal request says the same. It does not look up the name here: that
	// would end with a DNS error for this name.
	response, err := route.Client(5 * time.Second).Get("http://service.invalid/")
	if err == nil {
		response.Body.Close()
	}
	if !errors.Is(err, ErrProxyNames) {
		t.Fatalf("the request said %v", err)
	}
}

// Many proxies refuse a name with a general code. Only a proxy that reaches a
// server by its address and not by its name cannot look up names; a server that
// does not answer is another problem.
func TestCheckNamesTheRealProblem(t *testing.T) {
	for name, test := range map[string]struct {
		reply func(string) byte
		names bool
	}{
		"no name works":        {func(string) byte { return 4 }, true},
		"one server is closed": {func(name string) byte { return map[bool]byte{true: 5}[name == "service.invalid"] }, false},
	} {
		var route Route
		route.UseProxy(&Proxy{Mode: ProxyModeCustom, URL: startSOCKSProxy(t, test.reply)})
		_, err := route.Check(t.Context(), "https://service.invalid")
		if err == nil || errors.Is(err, ErrProxyNames) != test.names {
			t.Fatalf("%s: the check said %v", name, err)
		}
	}
}
