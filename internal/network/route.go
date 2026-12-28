package network

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Proxy is one complete proxy choice. A workspace that has its own choice uses
// all of it; no field comes from the application.
type Proxy struct {
	Mode    string `json:"proxy_mode,omitempty"`
	URL     string `json:"proxy_url,omitempty"`
	NoProxy string `json:"no_proxy,omitempty"`
	// LocalDNS lets this computer look up names for a SOCKS proxy that cannot.
	// The person accepts that the DNS server then sees every address.
	LocalDNS bool `json:"proxy_local_dns,omitempty"`
	// DirectPrograms lets terminals, agent commands, Git, language servers and
	// MCP servers ignore the choice. Agent programs always follow it, because
	// they use an account.
	DirectPrograms bool `json:"proxy_direct_programs,omitempty"`
	// DirectCalls lets the sound of a WebRTC call go around the proxy, which
	// cannot carry it. The person accepts that the service sees their address.
	DirectCalls bool `json:"proxy_direct_calls,omitempty"`
}

// DefaultNoProxy keeps requests to this computer away from a new proxy.
const DefaultNoProxy = "localhost, 127.0.0.1, ::1"

// Proxy returns the proxy part of the settings.
func (s Settings) Proxy() Proxy {
	return Proxy{Mode: s.ProxyMode, URL: s.ProxyURL, NoProxy: s.NoProxy, LocalDNS: s.LocalDNS, DirectPrograms: s.DirectPrograms, DirectCalls: s.DirectCalls}
}

// SetProxy replaces the proxy part of the settings.
func (s *Settings) SetProxy(p Proxy) {
	s.ProxyMode, s.ProxyURL, s.NoProxy = p.Mode, p.URL, p.NoProxy
	s.LocalDNS, s.DirectPrograms, s.DirectCalls = p.LocalDNS, p.DirectPrograms, p.DirectCalls
}

// Validate checks the choice without external I/O.
func (p Proxy) Validate() error {
	settings := DefaultSettings()
	settings.SetProxy(p)
	return settings.Validate()
}

// Route is how one workspace reaches the network. It is the only place that
// knows which proxy the workspace uses: its services ask the route for a
// client and never select a proxy. The proxy is read again for each request,
// so a change applies to the next request of every client.
//
// A nil Route is the application's route.
type Route struct {
	own atomic.Pointer[Proxy]
}

// Application is the route of work that belongs to no workspace, such as
// updates and the model catalog.
var Application *Route

// UseProxy gives the route its own proxy. Nil follows the application. A
// choice that is not valid blocks the route; it never falls back.
func (r *Route) UseProxy(p *Proxy) {
	if p != nil {
		var settings Settings
		settings.SetProxy(*p)
		p = new(Normalize(settings).Proxy())
	}
	r.own.Store(p)
}

// Proxy returns the choice that the next request uses.
func (r *Route) Proxy() Proxy {
	if r != nil {
		if own := r.own.Load(); own != nil {
			return *own
		}
	}
	return Current().Proxy()
}

// Client returns a client for this route. Unreadable certificate files give a
// client whose requests fail. The caller closes its idle connections.
func (r *Route) Client(timeout time.Duration) *http.Client {
	if timeout < 0 {
		return &http.Client{Transport: &errorRoundTripper{err: errors.New("HTTP client timeout must not be negative")}}
	}
	transport, err := r.Transport(0, 0)
	if err != nil {
		transport = &errorRoundTripper{err: err}
	}
	return &http.Client{Transport: transport, Timeout: timeout}
}

// Transport is Client for callers with their own time limits. Zero uses the
// limits of the Network settings.
func (r *Route) Transport(connect, handshake time.Duration) (http.RoundTripper, error) {
	settings := Current()
	if handshake > 0 {
		settings.TLSHandshakeTimeoutSeconds = max(1, int(handshake/time.Second))
	}
	return newTransport(settings, connect, r.Proxy)
}

type routeKey struct{}

// Context returns ctx for work of this route. Services that all workspaces
// share, such as the tool store, find the route of a call with RouteOf.
func (r *Route) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, routeKey{}, r)
}

// RouteOf returns the route that ctx carries, or the application's route.
func RouteOf(ctx context.Context) *Route {
	route, _ := ctx.Value(routeKey{}).(*Route)
	return route
}

// proxyVariables are the names that programs read, in capital letters.
var proxyVariables = []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY"}

// blockedProxy is given to programs when the choice is not valid. Nothing
// answers there, so a program that follows it cannot connect directly.
const blockedProxy = "http://proxy.invalid:1"

// Variables returns the environment variables that carry this choice to a
// program. They hold the proxy's user name and password, because programs
// have no other way to sign in.
func (p Proxy) Variables() map[string]string {
	out := p.variables()
	if runtime.GOOS != "windows" { // its names ignore case
		for _, name := range slices.Collect(maps.Keys(out)) {
			out[strings.ToLower(name)] = out[name]
		}
	}
	return out
}

func (p Proxy) variables() map[string]string {
	if p.DirectPrograms || p.Mode == ProxyModeDirect {
		return nil
	}
	if p.Mode == ProxyModeEnvironment {
		out := make(map[string]string)
		for _, name := range proxyVariables {
			if value := firstEnvironment(name, strings.ToLower(name)); value != "" {
				out[name] = p.programAddress(value)
			}
		}
		return out
	}
	address := blockedProxy
	if parsed, err := parseProxyURL(p.URL, true); err == nil && p.Mode == ProxyModeCustom {
		parsed.Scheme = lookupScheme(parsed.Scheme, p.LocalDNS)
		address = parsed.String()
	}
	skipped := strings.FieldsFunc(p.NoProxy, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' })
	return map[string]string{"HTTP_PROXY": address, "HTTPS_PROXY": address, "ALL_PROXY": address, "NO_PROXY": strings.Join(skipped, ",")}
}

// programAddress selects who looks up names when a program follows value, the
// address of a proxy from this computer's environment.
func (p Proxy) programAddress(value string) string {
	scheme, rest, ok := strings.Cut(value, "://")
	if !ok || !strings.HasPrefix(strings.ToLower(scheme), "socks") {
		return value
	}
	return lookupScheme(strings.ToLower(scheme), p.LocalDNS) + "://" + rest
}

// Environ returns the environment for a program that Crude starts: base with
// this proxy choice.
func (p Proxy) Environ(base []string) []string {
	if p.DirectPrograms {
		return base
	}
	if p.Mode == ProxyModeEnvironment {
		out := slices.Clone(base)
		for i, entry := range out {
			if name, value, _ := strings.Cut(entry, "="); slices.Contains(proxyVariables[:3], strings.ToUpper(name)) {
				out[i] = name + "=" + p.programAddress(value)
			}
		}
		return out
	}
	out := slices.DeleteFunc(slices.Clone(base), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(proxyVariables, strings.ToUpper(name))
	})
	variables := p.Variables()
	for _, name := range slices.Sorted(maps.Keys(variables)) {
		out = append(out, name+"="+variables[name])
	}
	return out
}

// Environ returns this process's environment for a program of this route.
func (r *Route) Environ() []string { return r.Proxy().Environ(os.Environ()) }

// One public server by its IP address and by its name. A proxy that reaches
// only the first cannot look up names.
const (
	checkNamesAddress = "1.1.1.1:443"
	checkNamesName    = "one.one.one.one:443"
)

// CheckResult is one connection that worked.
type CheckResult struct {
	Host string
	// Proxy is the proxy that the connection used, or "" for none.
	Proxy string
	Took  time.Duration
}

// Check sends one request to address, for example "https://api.example.com".
// Every answer of the server counts: the request carries no account.
func (r *Route) Check(ctx context.Context, address string) (CheckResult, error) {
	client := r.Client(0)
	defer client.CloseIdleConnections()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, address, nil)
	if err != nil {
		return CheckResult{}, err
	}
	result := CheckResult{Host: request.URL.Hostname()}
	if transport, ok := client.Transport.(*Transport); ok {
		proxy, err := transport.proxyFor(request.URL)
		if err != nil {
			return result, err
		}
		if proxy != nil {
			result.Proxy = proxy.Host
			if proxy.Scheme == "socks5h" || proxy.Scheme == "socks4a" {
				err := transport.checkNames(ctx, client, request, proxy, &result)
				return result, err
			}
		}
	}
	err = answered(client, request, &result)
	return result, err
}

// checkNames tells a proxy that cannot look up names from one that does not
// work and from a server that does not answer. It asks the proxy for the same
// public server by its IP address and by its name. The names go only to the
// proxy, so the check itself never asks a DNS server.
func (t *Transport) checkNames(ctx context.Context, client *http.Client, request *http.Request, proxy *url.URL, result *CheckResult) error {
	reach := func(address string) <-chan bool {
		reached := make(chan bool, 1)
		go func() {
			conn, err := t.dialProxyTunnel(ctx, "tcp", address, proxy)
			if err == nil {
				_ = conn.Close()
			}
			reached <- err == nil
		}()
		return reached
	}
	byAddress, byName := reach(checkNamesAddress), reach(checkNamesName)
	err := answered(client, request, result)
	if err == nil || errors.Is(err, ErrProxyUnreachable) || errors.Is(err, ErrProxySignIn) || errors.Is(err, ErrProxyNames) {
		return err
	}
	if <-byAddress && !<-byName {
		return ErrProxyNames
	}
	return err
}

func answered(client *http.Client, request *http.Request, result *CheckResult) error {
	started := time.Now()
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	_ = response.Body.Close()
	if response.StatusCode == http.StatusProxyAuthRequired {
		return ErrProxySignIn
	}
	result.Took = time.Since(started)
	return nil
}
