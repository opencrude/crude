package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"crude/core"
	"crude/core/coreprotocol"
	"crude/core/remoteaccess"
	"crude/core/remotelink"
	"crude/internal/network"
	"crude/types/usertext"
	"crude/workspace"
)

// coreRemote owns the web endpoint of remote access: HTTP or HTTPS
// listeners that serve the browser client, the device link for native
// clients and the terminal stream of browser shells. It never persists
// application settings. Its admission owner is installed before local serving.
//
// Direct network listeners use automatic HTTPS. Loopback and configured
// reverse proxies can use HTTP behind their own TLS endpoint. Every byte of a
// session is sealed end to end by the device link either way.
type coreRemote struct {
	mu         sync.Mutex
	dir        string
	runtime    *core.Runtime
	access     *remoteaccess.Authority
	logger     workspace.Logger
	ctx        context.Context
	cancel     context.CancelFunc
	stop       func() bool
	workers    sync.WaitGroup
	closed     bool
	done       chan struct{}
	err        error
	web        []*webEndpoint
	generation uint64
	follow     coreprotocol.RemoteAccessConfig
	interfaces []network.RemoteInterface
	pending    *remoteListenerChange
	terminals  *webTerminals

	// policy is the committed request policy; connections read it lock-free.
	policy atomic.Pointer[webPolicy]
}

// webEndpoint is one listening socket and the HTTP server on it.
type webEndpoint struct {
	listener    net.Listener
	server      *http.Server
	bindAddress string // requested bind/reuse key; address is the actual socket
	address     string
	retired     bool // mu protects retirement and failure
	failed      bool
}

// webPolicy is what a request is checked against. A change of certificate
// or public address applies to the next connection without a new socket.
type webPolicy struct {
	release     func()
	certificate *certificateSource // nil serves plain HTTP
	address     string             // advertised URL resolved once during preparation
	alternates  []string           // other live direct URLs, in selection order
	digest      string             // browser fingerprint of the automatic certificate
	hosts       map[string]bool    // allowed Host names; nil allows every name
	origins     []string           // extra WebSocket origins (the public host)
	prefix      string             // public path prefix a proxy may keep
}

// remoteListenerChange reserves the socket without publishing admission or
// settings. The application's config/accounts lock must cover Prepare, durable
// persistence and Commit (or Abort). Only one preparation can be outstanding.
type remoteListenerChange struct {
	host       *coreRemote
	config     coreprotocol.RemoteAccessConfig
	policy     *webPolicy
	endpoints  []*webEndpoint
	interfaces []network.RemoteInterface
	// displaced holds the endpoints that gave their port to the new set
	// (listenLocked). Until Commit a failure gives the port back.
	displaced []*webEndpoint
	finished  bool
	result    error
}

func remoteListenerConfig(settings network.Settings) (coreprotocol.RemoteAccessConfig, error) {
	settings = network.Normalize(settings)
	if err := settings.Validate(); err != nil {
		return coreprotocol.RemoteAccessConfig{}, err
	}
	config := coreprotocol.RemoteAccessConfig{
		Enabled: settings.RemoteAccessEnabled, ListenAddress: settings.RemoteListenAddress,
		PublicURL: settings.RemotePublicURL, CertificateID: settings.RemoteCertificateID, CertificateFile: settings.RemoteCertificateFile, KeyFile: settings.RemoteKeyFile,
		GracePeriod: time.Duration(settings.SessionGraceSeconds) * time.Second,
	}
	return config, remoteaccess.ValidateConfig(config)
}

// A nil host with an error is fatal: private identity/admission could not be
// installed safely. A non-nil host with an error retains a usable local core and
// can be repaired by a later Prepare/Commit; the caller must surface that error.
func newCoreRemote(ctx context.Context, runtime *core.Runtime, dir string, settings network.Settings, logger workspace.Logger) (*coreRemote, error) {
	access, err := remoteaccess.Open(dir, remoteaccess.Options{})
	if err != nil {
		return nil, fmt.Errorf("initialize private remote identity: %w", err)
	}
	if err := runtime.SetRemoteAccess(access); err != nil {
		return nil, err
	}
	owned, cancel := context.WithCancel(ctx)
	h := &coreRemote{dir: dir, runtime: runtime, access: access, logger: logger, ctx: owned, cancel: cancel, done: make(chan struct{})}
	h.terminals = newWebTerminals(owned, access, logger)
	// Parent cancellation closes prepared sockets as well as committed listeners.
	h.mu.Lock()
	h.workers.Go(h.watchInterfaces)
	h.stop = context.AfterFunc(ctx, func() { _ = h.Close() })
	h.mu.Unlock()
	change, err := h.Prepare(settings)
	if err == nil {
		err = change.Commit()
	} else {
		// The settings page shows why the endpoint is not listening.
		h.mu.Lock()
		if config, configErr := remoteListenerConfig(settings); configErr == nil && followsInterfaces(config) {
			h.follow = config
		}
		access.Publish("", err)
		h.mu.Unlock()
	}
	return h, err
}

func (h *coreRemote) recordErrorLocked(err error) {
	h.err = err
	if h.logger != nil {
		h.logger.Warn("REMOTE", "listener_failed", "error", err.Error())
	}
}

// Err reports the most recent rejected preparation or unexpected listener exit.
// Successful publication clears it. The application surfaces errors to shells.
func (h *coreRemote) Err() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.err
}

func (h *coreRemote) Prepare(settings network.Settings) (*remoteListenerChange, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.ctx.Err() != nil {
		return nil, net.ErrClosed
	}
	if h.pending != nil {
		return nil, errors.New("remote listener change is already prepared")
	}
	config, err := remoteListenerConfig(settings)
	if err != nil {
		h.recordErrorLocked(err)
		return nil, err
	}
	var interfaces []network.RemoteInterface
	if followsInterfaces(config) {
		interfaces = network.RemoteInterfaces()
	}
	return h.prepareLocked(config, interfaces)
}

// publish applies settings that are already on disk.
func (h *coreRemote) publish(settings network.Settings) error {
	change, err := h.Prepare(settings)
	if err != nil {
		return err
	}
	defer change.Abort()
	return change.Commit()
}

// remoteAccessChanged reports a change that needs new listeners. Only such a
// change may fail because of a port: a busy port must not refuse or drop an
// unrelated setting, such as a proxy or an account.
func remoteAccessChanged(before, after network.Settings) bool {
	old, oldErr := remoteListenerConfig(before)
	next, err := remoteListenerConfig(after)
	return oldErr != nil || err != nil || old != next
}

func (h *coreRemote) prepareLocked(config coreprotocol.RemoteAccessConfig, interfaces []network.RemoteInterface) (*remoteListenerChange, error) {
	c := &remoteListenerChange{host: h, config: config, interfaces: interfaces}
	if !config.Enabled {
		// A disabled profile holds no socket at all.
		h.pending = c
		return c, nil
	}
	addresses, err := network.ResolveListen(config.ListenAddress, interfaces)
	if err != nil {
		err = usertext.Explain(usertext.Sentence(err.Error()), err)
	} else {
		c.policy, err = newWebPolicy(config)
	}
	if err == nil {
		for _, address := range addresses {
			if err = c.listenLocked(address); err != nil {
				break
			}
			if c.policy.hosts != nil {
				host, _, _ := net.SplitHostPort(address)
				if host != "" {
					c.policy.hosts[strings.ToLower(host)] = true
				}
			}
		}
	}
	if err == nil {
		err = c.prepareHTTPSLocked()
	}

	if err != nil {
		c.closePreparedLocked()
		err = fmt.Errorf("cannot start remote access: %w", err)
		h.recordErrorLocked(err)
		c.restoreLocked()
		return nil, err
	}
	h.pending = c
	return c, nil
}

// All sockets share one policy and one certificate. Only the first live
// address goes into the QR code; proxy URLs supersede every direct address.
func (c *remoteListenerChange) prepareHTTPSLocked() error {
	config, policy := c.config, c.policy
	var names []string
	for _, e := range c.endpoints {
		address := publicAddress(config, e.address, c.interfaces)
		if address == "" {
			continue
		}
		if policy.address == "" {
			policy.address = address
		} else {
			policy.alternates = append(policy.alternates, address)
		}
		if config.PublicURL != "" {
			break
		}
		u, err := url.Parse(address)
		if err != nil {
			return err
		}
		names = append(names, u.Hostname())
	}
	if policy.address == "" {
		return usertext.InputError("No address is available. Connect to a network or choose another IP version.")
	}
	if config.CertificateID != "" {
		cert, release, err := c.host.access.SystemCertificate(c.host.ctx, config.CertificateID, policy.address)
		if err != nil {
			return err
		}
		policy.release = release
		policy.certificate = &certificateSource{cert: cert}
	} else if config.PublicURL == "" && policy.certificate == nil && strings.HasPrefix(policy.address, "https://") {
		return c.host.prepareLocalHTTPS(policy, names[1:]...)
	}
	if len(names) > 1 && policy.certificate != nil {
		leaf := policy.certificate.cert.Leaf
		for _, host := range names {
			if leaf == nil || leaf.VerifyHostname(host) != nil {
				return usertext.InputError("The certificate does not cover " + host + ". Choose a matching certificate.")
			}
		}
	}
	return nil
}

func (e *webEndpoint) closeLocked() {
	e.retired = true
	if e.server != nil {
		_ = e.server.Close()
	}
	// Serve might not yet have registered the listener with http.Server.
	_ = e.listener.Close()
}

func listenWeb(address string) (net.Listener, error) {
	family := "tcp"
	host, _, _ := net.SplitHostPort(address)
	switch network.AddressFamily(host) {
	case network.IPv4:
		family = "tcp4"
	case network.IPv6:
		family = "tcp6"
	}
	return net.Listen(family, address)
}

// Reuse unchanged sockets. Only a wildcard transition can require several
// existing listeners to give up the port before we can reserve its replacement.
func (c *remoteListenerChange) listenLocked(address string) error {
	for _, e := range c.endpoints {
		if e.bindAddress == address {
			return usertext.InputError("Two interfaces use the same address. Choose one.")
		}
	}
	for _, old := range c.host.web {
		if !old.failed && !old.retired && (old.bindAddress == address || old.address == address) {
			c.endpoints = append(c.endpoints, old)
			return nil
		}
	}
	listener, err := listenWeb(address)
	if err != nil {
		host, port, _ := net.SplitHostPort(address)
		displaced := false
		for _, old := range c.host.web {
			before, p, _ := net.SplitHostPort(old.address)
			if old.failed || old.retired || p != port || slices.Contains(c.endpoints, old) {
				continue
			}
			if version := network.AddressFamily(host); version != "" {
				wildcard := net.ParseIP(host).IsUnspecified() || net.ParseIP(before).IsUnspecified()
				if !wildcard || version != network.AddressFamily(before) {
					continue
				}
			}
			old.closeLocked()
			c.displaced = append(c.displaced, old)
			displaced = true
		}
		if !displaced {
			return listenRefusal(address, err)
		}
		listener, err = listenWeb(address)
		if err != nil {
			return listenRefusal(address, err)
		}
	}
	c.endpoints = append(c.endpoints, &webEndpoint{listener: listener, bindAddress: address, address: listener.Addr().String()})
	return nil
}

func (c *remoteListenerChange) restoreLocked() {
	h := c.host
	if h.closed || h.ctx.Err() != nil {
		return
	}
	for _, old := range c.displaced {
		listener, err := listenWeb(old.address)
		if err != nil {
			old.failed = true
			err = fmt.Errorf("remote access endpoint stopped: %w", err)
			h.access.Publish("", err)
			h.recordErrorLocked(err)
			continue
		}
		replacement := &webEndpoint{listener: listener, bindAddress: old.bindAddress, address: old.address}
		h.web[slices.Index(h.web, old)] = replacement
		h.startLocked(replacement)
	}
}

func (c *remoteListenerChange) closePreparedLocked() {
	if c.policy != nil && c.policy.release != nil {
		c.policy.release()
	}
	for _, e := range c.endpoints {
		if e.server == nil {
			e.closeLocked()
		}
	}
}

// Abort releases only this transaction's reserved socket. It never closes a
// shared existing endpoint and has no effect after a successful Commit.
func (c *remoteListenerChange) Abort() {
	h := c.host
	h.mu.Lock()
	defer h.mu.Unlock()
	if c.finished {
		return
	}
	c.finished, c.result = true, errors.New("remote listener change was aborted")
	c.closePreparedLocked()
	c.restoreLocked()
	h.pending = nil
}

// Commit must follow durable application persistence. All fallible binding and
// validation happened in Prepare; this publishes the admission policy and swaps
// the serving endpoint. Established device links on an old endpoint stay open.
func (c *remoteListenerChange) Commit() error {
	h := c.host
	h.mu.Lock()
	defer h.mu.Unlock()
	return c.commitLocked()
}

func (c *remoteListenerChange) commitLocked() error {
	h := c.host
	if c.finished {
		return c.result
	}
	c.finished = true
	h.pending = nil
	if h.closed || h.ctx.Err() != nil {
		c.closePreparedLocked()
		c.result = net.ErrClosed
		return c.result
	}
	if err := h.runtime.ConfigureRemoteAccess(c.config); err != nil {
		c.closePreparedLocked()
		c.result = err
		h.recordErrorLocked(err)
		c.restoreLocked()
		return err
	}
	old := h.web
	h.web = c.endpoints
	h.generation++
	h.follow, h.interfaces = c.config, c.interfaces
	if previous := h.policy.Swap(c.policy); previous != nil && previous.release != nil {
		previous.release()
	}
	for _, e := range old {
		if !slices.Contains(h.web, e) {
			e.closeLocked()
		}
	}
	if !c.config.Enabled {
		h.err = nil
		h.terminals.closeAll()
		h.access.Publish("", nil)
		return nil
	}
	for _, e := range h.web {
		if e.server == nil {
			h.startLocked(e)
		}
	}
	if slices.ContainsFunc(h.web, func(e *webEndpoint) bool { return e.failed }) {
		return nil
	}
	h.err = nil
	h.access.PublishEndpoint(c.policy.address, c.policy.digest, nil, c.policy.alternates...)
	return nil
}

// newWebPolicy loads the certificate and derives the allowed names. A
// configured public address pins Host names, which defeats DNS rebinding.
func newWebPolicy(config coreprotocol.RemoteAccessConfig) (*webPolicy, error) {
	policy := &webPolicy{}
	if config.CertificateFile != "" {
		source, err := loadCertificate(config.CertificateFile, config.KeyFile)
		if err != nil {
			return nil, err
		}
		policy.certificate = source
	}
	if config.PublicURL != "" {
		public, err := remoteaccess.ParsePublicURL(config.PublicURL)
		if err != nil {
			return nil, err
		}
		policy.prefix = strings.TrimSuffix(public.Path, "/")
		policy.origins = []string{public.Host}
		policy.hosts = map[string]bool{strings.ToLower(public.Hostname()): true, "localhost": true, "127.0.0.1": true, "::1": true}
	}
	return policy, nil
}

// publicAddress respects a configured proxy URL and explicit binds. A TCP
// wildcard may appear as [::] even when the requested address was 0.0.0.0.
func publicAddress(config coreprotocol.RemoteAccessConfig, address string, interfaces []network.RemoteInterface) string {
	if config.PublicURL != "" {
		return strings.TrimSuffix(config.PublicURL, "/") + "/"
	}
	scheme := "http"
	bind, _, _ := net.SplitHostPort(address)
	if strings.Contains(config.ListenAddress, ",") || config.CertificateFile != "" || config.CertificateID != "" || !net.ParseIP(bind).IsLoopback() && !strings.EqualFold(bind, "localhost") {
		scheme = "https"
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return scheme + "://" + address + "/"
	}
	if ip := net.ParseIP(host); host == "" || ip.IsUnspecified() {
		family := network.AddressFamily(host)
		if requested, _, _ := net.SplitHostPort(config.ListenAddress); requested == "0.0.0.0" {
			family = network.IPv4
		}
		host = network.PairingHost(interfaces, family)
		if host == "" {
			// A dual wildcard may have only one routed family. Do not invent a
			// second link, or put a wildcard literal into a certificate.
			if strings.HasPrefix(config.ListenAddress, ":") {
				return ""
			}
			host, _ = os.Hostname()
			if host == "" {
				return ""
			}
		}
	}
	return (&url.URL{Scheme: scheme, Host: net.JoinHostPort(host, port), Path: "/"}).String()
}

func (h *coreRemote) startLocked(endpoint *webEndpoint) {
	endpoint.server = &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		BaseContext:       func(net.Listener) context.Context { return h.ctx },
		// Failed TLS handshakes and broken requests from the network are
		// routine. They go to the debug log, never to standard error.
		ErrorLog: log.New(serverLog{h.logger}, "", 0),
	}
	listener := &policyListener{Listener: endpoint.listener, policy: &h.policy}
	h.workers.Go(func() {
		err := endpoint.server.Serve(listener)
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.closed || endpoint.retired || h.ctx.Err() != nil || errors.Is(err, http.ErrServerClosed) {
			return
		}
		endpoint.failed = true
		err = fmt.Errorf("remote access endpoint stopped: %w", err)
		h.access.Publish("", err)
		h.recordErrorLocked(err)
	})
}

// ServeHTTP routes one request of the web endpoint. It serves only this
// endpoint's own paths, never a shared default mux.
func (h *coreRemote) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	policy := h.policy.Load()
	if policy == nil {
		http.Error(w, "remote access is off", http.StatusServiceUnavailable)
		return
	}
	// A keep-alive connection may predate the switch to HTTPS on this port.
	// Enforce the committed policy before serving the page or upgrading a link.
	if policy.certificate != nil && r.TLS == nil {
		w.Header().Set("Connection", "close")
		http.Error(w, "This address now requires HTTPS. Open the new link in Remote access.", http.StatusBadRequest)
		return
	}
	if policy.hosts != nil {
		name := r.Host
		if host, _, err := net.SplitHostPort(name); err == nil {
			name = host
		}
		if !policy.hosts[strings.ToLower(strings.Trim(name, "[]"))] {
			http.Error(w, "This address is not the public address set in Crude's remote access settings.", http.StatusMisdirectedRequest)
			return
		}
	}
	path := r.URL.Path
	if policy.prefix != "" {
		if path == policy.prefix {
			// Relative page addresses need the trailing slash.
			http.Redirect(w, r, policy.prefix+"/", http.StatusMovedPermanently)
			return
		}
		if strings.HasPrefix(path, policy.prefix+"/") {
			path = strings.TrimPrefix(path, policy.prefix)
		}
	}
	switch path {
	case remoteLinkPath:
		h.serveSocket(w, r, policy, func(ctx context.Context, socket *websocket.Conn, _ <-chan time.Duration) error {
			return core.ServeLink(ctx, h.runtime, remotelink.WebSocket(socket))
		})
	case remoteTerminalPath:
		h.serveSocket(w, r, policy, func(ctx context.Context, socket *websocket.Conn, roundTrips <-chan time.Duration) error {
			return h.terminals.serve(ctx, remotelink.WebSocket(socket), roundTrips)
		})
	default:
		clientPage.Serve(w, r, path)
	}
}

const (
	remoteLinkPath     = "/link"
	remoteTerminalPath = "/terminal"
)

// serveSocket upgrades to a binary WebSocket and runs fn until it returns or
// the endpoint closes. fn gets the round trips that the keep-alive measures.
// Close joins every running socket.
func (h *coreRemote) serveSocket(w http.ResponseWriter, r *http.Request, policy *webPolicy, fn func(context.Context, *websocket.Conn, <-chan time.Duration) error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		http.Error(w, "remote access is closing", http.StatusServiceUnavailable)
		return
	}
	h.workers.Add(1)
	h.mu.Unlock()
	defer h.workers.Done()
	// Records are sealed and random: compression gains nothing and would
	// leak plaintext lengths through the compressed size.
	socket, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: policy.origins, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(h.ctx)
	var pinger sync.WaitGroup
	roundTrips := make(chan time.Duration, 1)
	pinger.Go(func() { keepAlive(ctx, socket, socketPing, socketPingTimeout, roundTrips) })
	err = fn(ctx, socket, roundTrips)
	cancel()
	pinger.Wait()
	if err != nil && h.logger != nil && h.ctx.Err() == nil && !errors.Is(err, context.Canceled) {
		h.logger.Debug("REMOTE", "socket_closed", "path", r.URL.Path, "error", err.Error())
	}
	_ = socket.CloseNow()
}

// socketPing is how often a socket is checked. Proxies such as nginx close a
// connection after 60 idle seconds by default, and a phone that sleeps never
// closes its sockets: the ping keeps the first open and finds the second. Its
// round trip is the connection signal that the person sees, so it is short
// enough to follow a phone that moves.
const (
	socketPing        = 10 * time.Second
	socketPingTimeout = 20 * time.Second
	// socketFirstPing measures a new connection soon after it opens.
	socketFirstPing = time.Second
	// socketSamples is how many round trips one signal is taken from.
	socketSamples = 3
)

// keepAlive pings the peer until ctx ends. A peer that does not answer in
// time loses the socket, which ends the session's read loop. Ping needs a
// concurrent reader; the device link always reads.
//
// Each answer puts the round trip in roundTrips, replacing one not yet read.
// It is the best of the last few: a phone's radio sleeps between packets, and
// the first packet after a rest waits for it, which says nothing about the
// connection in use.
func keepAlive(ctx context.Context, socket *websocket.Conn, every, timeout time.Duration, roundTrips chan time.Duration) {
	timer := time.NewTimer(min(every, socketFirstPing))
	defer timer.Stop()
	var samples []time.Duration
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		pingCtx, cancel := context.WithTimeout(ctx, timeout)
		sent := time.Now()
		err := socket.Ping(pingCtx)
		cancel()
		if err != nil {
			_ = socket.CloseNow()
			return
		}
		samples = append(samples, max(time.Microsecond, time.Since(sent)))
		samples = samples[max(0, len(samples)-socketSamples):]
		select {
		case <-roundTrips:
		default:
		}
		roundTrips <- slices.Min(samples)
		timer.Reset(every)
	}
}

// serverLog sends the HTTP server's own messages to the debug log.
type serverLog struct{ logger workspace.Logger }

func (l serverLog) Write(p []byte) (int, error) {
	if l.logger != nil {
		l.logger.Debug("REMOTE", "http_server", "message", strings.TrimSpace(string(p)))
	}
	return len(p), nil
}

// Close cancels and joins every socket, hosted shell and serve loop.
// Runtime remains owned by RunCore and is closed separately.
func (h *coreRemote) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		<-h.done
		return nil
	}
	h.closed = true
	h.cancel()
	if previous := h.policy.Swap(nil); previous != nil && previous.release != nil {
		previous.release()
	}
	if h.stop != nil {
		h.stop()
	}
	if h.pending != nil {
		c := h.pending
		c.finished, c.result = true, net.ErrClosed
		c.closePreparedLocked()
		h.pending = nil
	}
	for _, e := range h.web {
		e.closeLocked()
	}
	h.mu.Unlock()
	h.terminals.closeAll()
	h.workers.Wait()
	h.terminals.wait()
	close(h.done)
	return nil
}

// policyListener wraps each accepted connection in TLS when the committed
// policy has a certificate. A certificate change applies to new connections.
type policyListener struct {
	net.Listener
	policy *atomic.Pointer[webPolicy]
}

func (l *policyListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if policy := l.policy.Load(); policy != nil && policy.certificate != nil {
		return tls.Server(conn, policy.certificate.config()), nil
	}
	return conn, nil
}

// certificateSource serves a certificate and key from files and reloads them
// when they change on disk, so a renewed certificate needs no restart.
type certificateSource struct {
	certFile, keyFile string
	mu                sync.Mutex
	cert              *tls.Certificate
	checked           time.Time
	renew             func() (*tls.Certificate, error)
}

const certificateRecheck = time.Minute

func loadCertificate(certFile, keyFile string) (*certificateSource, error) {
	s := &certificateSource{certFile: certFile, keyFile: keyFile}
	cert, err := s.read()
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return nil, usertext.InputError("Crude cannot read the certificate or key. Ask for read access or choose another certificate.")
		}
		return nil, usertext.Explain("Crude cannot use the certificate and its key. Choose a certificate and the key that belongs to it.", fmt.Errorf("load the remote access certificate: %w", err))
	}
	s.cert, s.checked = cert, time.Now()
	return s, nil
}

// Read the pair once per recheck. Size and mtime can both stay the same
// during renewal. Validate the same bytes we will serve, not a second read.
func (s *certificateSource) read() (*tls.Certificate, error) {
	for _, path := range []string{s.certFile, s.keyFile} {
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("choose a regular certificate and key file")
		}
	}
	cert, err := tls.LoadX509KeyPair(s.certFile, s.keyFile)
	if err != nil {
		return nil, err
	}
	return &cert, nil
}

// current returns the newest valid certificate. A broken renewal keeps the
// last good certificate in service.
func (s *certificateSource) current() *tls.Certificate {
	s.mu.Lock()
	defer s.mu.Unlock()
	if (s.renew == nil && s.certFile == "") || time.Since(s.checked) < certificateRecheck {
		return s.cert
	}
	s.checked = time.Now()
	if s.renew != nil {
		if time.Until(s.cert.Leaf.NotAfter) < localRenewBefore {
			if cert, err := s.renew(); err == nil {
				s.cert = cert
			}
		}
		return s.cert
	}
	if cert, err := s.read(); err == nil {
		s.cert = cert
	}
	return s.cert
}

func (s *certificateSource) config() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			cert := s.current()
			if s.certFile == "" && time.Now().After(cert.Leaf.NotAfter) {
				return nil, errors.New("the local certificate expired. Turn remote access off and on to renew it")
			}
			return cert, nil
		},
	}
}
