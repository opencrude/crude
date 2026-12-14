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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"crude/app/internal/webpage"
	"crude/core"
	"crude/core/coreprotocol"
	"crude/core/remoteaccess"
	"crude/core/remotelink"
	"crude/internal/network"
	"crude/workspace"
)

// coreRemote owns the web endpoint of remote access: one HTTP or HTTPS
// listener that serves the browser client, the device link for native
// clients and the terminal stream of browser shells. It never persists
// application settings. Its admission owner is installed before local serving.
//
// The endpoint is plain HTTP on loopback by default. The user puts it behind
// Tailscale or their own TLS proxy, or gives a certificate. Every byte of a
// session is sealed end to end by the device link either way.
type coreRemote struct {
	mu        sync.Mutex
	runtime   *core.Runtime
	access    *remoteaccess.Authority
	logger    workspace.Logger
	ctx       context.Context
	cancel    context.CancelFunc
	stop      func() bool
	workers   sync.WaitGroup
	closed    bool
	done      chan struct{}
	err       error
	web       *webEndpoint
	pending   *remoteListenerChange
	terminals *webTerminals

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
	certificate *certificateSource // nil serves plain HTTP
	hosts       map[string]bool    // allowed Host names; nil allows every name
	origins     []string           // extra WebSocket origins (the public host)
	prefix      string             // public path prefix a proxy may keep
}

// remoteListenerChange reserves the socket without publishing admission or
// settings. The application's config/accounts lock must cover Prepare, durable
// persistence and Commit (or Abort). Only one preparation can be outstanding.
type remoteListenerChange struct {
	host        *coreRemote
	config      coreprotocol.RemoteAccessConfig
	policy      *webPolicy
	endpoint    *webEndpoint
	newEndpoint bool
	finished    bool
	result      error
}

func remoteListenerConfig(settings network.Settings) (coreprotocol.RemoteAccessConfig, error) {
	settings = network.Normalize(settings)
	if err := settings.Validate(); err != nil {
		return coreprotocol.RemoteAccessConfig{}, err
	}
	config := coreprotocol.RemoteAccessConfig{
		Enabled: settings.RemoteAccessEnabled, ListenAddress: settings.RemoteListenAddress,
		PublicURL: settings.RemotePublicURL, CertificateFile: settings.RemoteCertificateFile, KeyFile: settings.RemoteKeyFile,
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
	h := &coreRemote{runtime: runtime, access: access, logger: logger, ctx: owned, cancel: cancel, done: make(chan struct{})}
	h.terminals = newWebTerminals(owned, access, logger)
	// Parent cancellation closes prepared sockets as well as committed listeners.
	h.mu.Lock()
	h.stop = context.AfterFunc(ctx, func() { _ = h.Close() })
	h.mu.Unlock()
	change, err := h.Prepare(settings)
	if err == nil {
		err = change.Commit()
	} else {
		// The settings page shows why the endpoint is not listening.
		access.Publish("", err)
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
	c := &remoteListenerChange{host: h, config: config}
	if !config.Enabled {
		// A disabled profile holds no socket at all.
		h.pending = c
		return c, nil
	}
	c.policy, err = newWebPolicy(config)
	if err == nil {
		c.endpoint = h.web
		if c.endpoint == nil || c.endpoint.failed || (c.endpoint.bindAddress != config.ListenAddress && c.endpoint.address != config.ListenAddress) {
			var listener net.Listener
			listener, err = net.Listen("tcp", config.ListenAddress)
			if err == nil {
				c.endpoint = &webEndpoint{listener: listener, bindAddress: config.ListenAddress, address: listener.Addr().String()}
				c.newEndpoint = true
			}
		}
	}
	if err != nil {
		err = fmt.Errorf("prepare the remote access address %s: %w", config.ListenAddress, err)
		h.recordErrorLocked(err)
		return nil, err
	}
	h.pending = c
	return c, nil
}

func (c *remoteListenerChange) closePreparedLocked() {
	if c.newEndpoint {
		_ = c.endpoint.listener.Close()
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
	h.pending = nil
}

// Commit must follow durable application persistence. All fallible binding and
// validation happened in Prepare; this publishes the admission policy and swaps
// the serving endpoint. Established device links on an old endpoint stay open.
func (c *remoteListenerChange) Commit() error {
	h := c.host
	h.mu.Lock()
	defer h.mu.Unlock()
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
		return err
	}
	old := h.web
	h.web = c.endpoint
	if c.policy != nil {
		h.policy.Store(c.policy)
	}
	if old != nil && old != c.endpoint {
		old.retired = true
		_ = old.server.Close()
	}
	if !c.config.Enabled {
		h.err = nil
		h.terminals.closeAll()
		h.access.Publish("", nil)
		return nil
	}
	if c.endpoint.address == c.config.ListenAddress {
		c.endpoint.bindAddress = c.config.ListenAddress
	}
	if c.newEndpoint {
		h.startLocked(c.endpoint)
	}
	if c.endpoint.failed {
		return nil // the serve loop already published its failure
	}
	h.err = nil
	h.access.Publish(publicAddress(c.config, c.endpoint.address), nil)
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
		if host, _, err := net.SplitHostPort(config.ListenAddress); err == nil && host != "" {
			policy.hosts[strings.ToLower(host)] = true
		}
	}
	return policy, nil
}

// publicAddress is the address a device opens. A configured public URL wins:
// it names the proxy. Otherwise the socket's own address, with this
// computer's name in place of a wildcard host.
func publicAddress(config coreprotocol.RemoteAccessConfig, address string) string {
	if config.PublicURL != "" {
		return strings.TrimSuffix(config.PublicURL, "/") + "/"
	}
	scheme := "http"
	if config.CertificateFile != "" {
		scheme = "https"
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return scheme + "://" + address + "/"
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		if name, err := os.Hostname(); err == nil && name != "" {
			host = name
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
		h.serveSocket(w, r, policy, func(ctx context.Context, socket *websocket.Conn) error {
			return core.ServeLink(ctx, h.runtime, remotelink.WebSocket(socket))
		})
	case remoteTerminalPath:
		h.serveSocket(w, r, policy, func(ctx context.Context, socket *websocket.Conn) error {
			return h.terminals.serve(ctx, remotelink.WebSocket(socket))
		})
	default:
		webpage.Serve(w, r, path)
	}
}

const (
	remoteLinkPath     = "/link"
	remoteTerminalPath = "/terminal"
)

// serveSocket upgrades to a binary WebSocket and runs fn until it returns or
// the endpoint closes. Close joins every running socket.
func (h *coreRemote) serveSocket(w http.ResponseWriter, r *http.Request, policy *webPolicy, fn func(context.Context, *websocket.Conn) error) {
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
	pinger.Go(func() { keepAlive(ctx, socket, socketPing, socketPingTimeout) })
	err = fn(ctx, socket)
	cancel()
	pinger.Wait()
	if err != nil && h.logger != nil && h.ctx.Err() == nil && !errors.Is(err, context.Canceled) {
		h.logger.Debug("REMOTE", "socket_closed", "path", r.URL.Path, "error", err.Error())
	}
	_ = socket.CloseNow()
}

// socketPing is how often an idle socket is checked. Proxies such as nginx
// close a connection after 60 idle seconds by default, and a phone that
// sleeps never closes its sockets: the ping keeps the first open and finds
// the second.
const (
	socketPing        = 25 * time.Second
	socketPingTimeout = 20 * time.Second
)

// keepAlive pings the peer until ctx ends. A peer that does not answer in
// time loses the socket, which ends the session's read loop. Ping needs a
// concurrent reader; the device link always reads.
func keepAlive(ctx context.Context, socket *websocket.Conn, every, timeout time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		pingCtx, cancel := context.WithTimeout(ctx, timeout)
		err := socket.Ping(pingCtx)
		cancel()
		if err != nil {
			_ = socket.CloseNow()
			return
		}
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
	if h.stop != nil {
		h.stop()
	}
	if h.pending != nil {
		c := h.pending
		c.finished, c.result = true, net.ErrClosed
		c.closePreparedLocked()
		h.pending = nil
	}
	if h.web != nil {
		h.web.retired = true
		if h.web.server != nil {
			_ = h.web.server.Close()
		} else {
			_ = h.web.listener.Close()
		}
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
	stamp             string
	checked           time.Time
}

const certificateRecheck = time.Minute

func loadCertificate(certFile, keyFile string) (*certificateSource, error) {
	s := &certificateSource{certFile: certFile, keyFile: keyFile}
	cert, stamp, err := s.read()
	if err != nil {
		return nil, fmt.Errorf("load the remote access certificate: %w", err)
	}
	s.cert, s.stamp, s.checked = cert, stamp, time.Now()
	return s, nil
}

func (s *certificateSource) read() (*tls.Certificate, string, error) {
	stamp, err := s.fileStamp()
	if err != nil {
		return nil, "", err
	}
	cert, err := tls.LoadX509KeyPair(s.certFile, s.keyFile)
	if err != nil {
		return nil, "", err
	}
	return &cert, stamp, nil
}

func (s *certificateSource) fileStamp() (string, error) {
	var stamp strings.Builder
	for _, path := range []string{s.certFile, s.keyFile} {
		info, err := os.Stat(path)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&stamp, "%d:%d;", info.Size(), info.ModTime().UnixNano())
	}
	return stamp.String(), nil
}

// current returns the newest valid certificate. A broken renewal keeps the
// last good certificate in service.
func (s *certificateSource) current() *tls.Certificate {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.checked) < certificateRecheck {
		return s.cert
	}
	s.checked = time.Now()
	if stamp, err := s.fileStamp(); err == nil && stamp != s.stamp {
		if cert, stamp, err := s.read(); err == nil {
			s.cert, s.stamp = cert, stamp
		}
	}
	return s.cert
}

func (s *certificateSource) config() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return s.current(), nil
		},
	}
}
