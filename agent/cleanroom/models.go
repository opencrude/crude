package cleanroom

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"crude/agent/provider"
	"crude/internal/network"
)

// relayPrefix starts the path of every model relay request:
// /r/<grant>/<the provider's own path>.
const relayPrefix = "/r/"

// ConnectionFunc returns a provider bound to a saved account, with its
// credentials, for the model relay.
type ConnectionFunc func(accountID string) (*provider.Provider, error)

// ModelRelay answers the clean room's model requests on the host. The guest
// sends a request without any credential to its loopback port; the guest's
// forwarder carries it over vsock to this relay. The relay finds the account
// that the request's grant names, sends the request to the account's own
// server with the account's credentials, and streams the answer back.
// It audits each request. A grant names one account of one clean room start;
// a request with any other grant is refused.
type ModelRelay struct {
	audit      *Audit
	connection ConnectionFunc
	transport  http.RoundTripper

	mu        sync.Mutex
	grants    map[string]string // grant -> account id
	byAccount map[string]string // account id -> grant
	server    *http.Server
}

// NewModelRelay makes a relay for the given accounts. It returns the relay
// and each account's grant.
func NewModelRelay(audit *Audit, connection ConnectionFunc, accounts []string) (*ModelRelay, map[string]string, error) {
	relay := &ModelRelay{audit: audit, connection: connection, grants: map[string]string{}, byAccount: map[string]string{}}
	grants, err := relay.Grant(accounts)
	if err != nil {
		return nil, nil, err
	}
	return relay, grants, nil
}

// Grant gives the relay's clean room the use of more accounts. An account
// that has a grant keeps it. It returns the grant of every account that the
// relay serves.
func (m *ModelRelay) Grant(accounts []string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range accounts {
		if _, ok := m.byAccount[id]; ok {
			continue
		}
		grant, err := randomGrant()
		if err != nil {
			return nil, err
		}
		m.grants[grant] = id
		m.byAccount[id] = grant
	}
	out := make(map[string]string, len(m.byAccount))
	maps.Copy(out, m.byAccount)
	return out, nil
}

func randomGrant() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// GuestBase is the base address of an account for Crude in the clean room.
func GuestBase(port int, grant string) string {
	return "http://127.0.0.1:" + strconv.Itoa(port) + relayPrefix + grant
}

// Serve answers requests from a listener until Close.
func (m *ModelRelay) Serve(listener net.Listener) {
	server := &http.Server{
		Handler:           m,
		ReadHeaderTimeout: 30 * time.Second,
	}
	m.mu.Lock()
	m.server = server
	m.mu.Unlock()
	_ = server.Serve(listener)
}

// Close stops the relay and ends its requests.
func (m *ModelRelay) Close() error {
	m.mu.Lock()
	server := m.server
	m.mu.Unlock()
	if server == nil {
		return nil
	}
	return server.Close()
}

// credentialHeaders are removed from every guest request before the host's
// credentials are added: the guest holds none, and a guest that names its
// own must not reach the account's server with it.
var credentialHeaders = []string{"Authorization", "Proxy-Authorization", "X-Api-Key", "Api-Key", "X-Goog-Api-Key", "Cookie", "Chatgpt-Account-Id"}

func (m *ModelRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	record := AuditRecord{Direction: ModelRequest, Method: r.Method, Decision: Allowed}
	refuse := func(status int, reason string) {
		record.Decision, record.Reason, record.Status = Refused, reason, status
		_ = m.audit.Record(record)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": "Crude's clean room relay refused this request: " + reason + "."}})
	}
	rest, ok := strings.CutPrefix(r.URL.Path, relayPrefix)
	if !ok {
		refuse(http.StatusNotFound, "the address is not a model relay address")
		return
	}
	grant, tail, _ := strings.Cut(rest, "/")
	m.mu.Lock()
	accountID, granted := m.grants[grant]
	m.mu.Unlock()
	if !granted {
		refuse(http.StatusForbidden, "the request names an account that this clean room may not use")
		return
	}
	record.Account = accountID
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		refuse(http.StatusMethodNotAllowed, "the relay forwards only GET and POST requests")
		return
	}
	if tail != "" && (path.Clean("/"+tail) != "/"+strings.TrimSuffix(tail, "/") || strings.Contains(tail, "..")) {
		refuse(http.StatusBadRequest, "the request path is not clean")
		return
	}
	p, err := m.connection(accountID)
	if err != nil {
		refuse(http.StatusBadGateway, "the account is not available: "+err.Error())
		return
	}
	target, err := url.Parse(strings.TrimRight(p.BaseURL, "/") + "/" + tail)
	if err != nil || (target.Scheme != "https" && target.Scheme != "http") || target.Host == "" {
		refuse(http.StatusBadGateway, "the account has no valid server address")
		return
	}
	target.RawQuery = r.URL.RawQuery
	record.Target = target.Host + target.Path
	credentials, err := p.CredentialHeaders(r.Context())
	if err != nil {
		refuse(http.StatusBadGateway, "the account's credentials could not be read: "+err.Error())
		return
	}
	transport := m.transport
	if transport == nil {
		transport, err = network.NewTransport(network.Current(), 30*time.Second)
		if err != nil {
			refuse(http.StatusBadGateway, "the network settings could not be used: "+err.Error())
			return
		}
	}
	counted := &countingReader{reader: r.Body}
	r.Body = io.NopCloser(counted)
	counter := &countingWriter{ResponseWriter: w}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(out *httputil.ProxyRequest) {
			out.Out.URL = target
			out.Out.Host = target.Host
			for _, name := range credentialHeaders {
				out.Out.Header.Del(name)
			}
			for name := range credentials {
				out.Out.Header.Del(name)
			}
			for name, values := range credentials {
				for _, value := range values {
					out.Out.Header.Add(name, value)
				}
			}
			out.Out.Header.Del("X-Forwarded-For")
		},
		Transport:     transport,
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			record.Status = http.StatusBadGateway
			if !errors.Is(err, context.Canceled) {
				w.WriteHeader(http.StatusBadGateway)
			}
		},
		ModifyResponse: func(response *http.Response) error {
			record.Status = response.StatusCode
			return nil
		},
	}
	proxy.ServeHTTP(counter, r)
	record.Bytes, record.ResponseBytes = counted.n, counter.n
	_ = m.audit.Record(record)
}

type countingReader struct {
	reader io.Reader
	n      int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	c.n += int64(n)
	return n, err
}

type countingWriter struct {
	http.ResponseWriter
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.ResponseWriter.Write(p)
	c.n += int64(n)
	return n, err
}

func (c *countingWriter) Flush() {
	if flusher, ok := c.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (c *countingWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }
