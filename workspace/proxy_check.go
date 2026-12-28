package workspace

import (
	"context"
	"errors"
	"net"
	"net/url"
	"time"

	"crude/internal/network"
	"crude/types/usertext"
)

const (
	proxyCheckTimeout = 15 * time.Second
	// proxyCheckAddress is used when the main agent has no server on the
	// internet.
	proxyCheckAddress = "https://example.com"
)

// PrepareProxyCheck captures the server of the main agent's account. The
// returned operation tries to reach it with proxy, or with the application's
// choice when proxy is nil. It sends no account data.
func (w *Workspace) PrepareProxyCheck(proxy *network.Proxy) func(context.Context) (network.CheckResult, error) {
	address := w.proxyCheckAddress()
	return func(ctx context.Context) (network.CheckResult, error) {
		if proxy != nil {
			if err := proxy.Validate(); err != nil {
				return network.CheckResult{}, usertext.InputError("Enter the address of the proxy.")
			}
		}
		var route network.Route
		route.UseProxy(proxy)
		ctx, cancel := context.WithTimeout(ctx, proxyCheckTimeout)
		defer cancel()
		result, err := route.Check(ctx, address)
		return result, proxyProblem(result, err)
	}
}

func (w *Workspace) proxyCheckAddress() string {
	if w.sessionCfg == nil {
		return proxyCheckAddress
	}
	account, ok := w.AllAccounts()[w.sessionCfg.ActiveDefaultCategory().AccountID]
	if !ok {
		return proxyCheckAddress
	}
	server, err := url.Parse(account.Connection.ProviderURL)
	if err != nil || server.Scheme != "https" || server.Host == "" || server.Hostname() == "localhost" || net.ParseIP(server.Hostname()) != nil {
		return proxyCheckAddress
	}
	return "https://" + server.Host
}

// proxyProblem says in plain words why a connection did not work.
func proxyProblem(result network.CheckResult, err error) error {
	server := result.Proxy
	if server == "" {
		server = result.Host
	}
	var timeout net.Error
	switch {
	case err == nil:
		return nil
	case errors.Is(err, network.ErrProxySignIn):
		return usertext.InputError("The proxy " + server + " did not accept the user name and password.")
	case errors.Is(err, network.ErrProxyNames):
		return usertext.InputError("The proxy works, but it cannot look up names. Use another proxy, or select On this computer for Name lookup and accept the risk.")
	case errors.Is(err, network.ErrProxyUnreachable):
		return usertext.InputError("No proxy answers at " + server + ". Check the address and make sure that the proxy runs.")
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return usertext.InputError(server + " did not answer in time.")
	case result.Proxy != "":
		return usertext.InputError("The proxy " + server + " could not reach " + result.Host + ". Check the type of the proxy.")
	default:
		return usertext.InputError("Could not reach " + result.Host + ". Check the network connection.")
	}
}
