package kernelruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"crude/internal/network"
	"crude/types/usertext"
)

// A server is private to the core. Never return transport errors, response
// bodies or redirects: any of them can contain the submitted credentials.
type server struct {
	base, host, auth string
	client           *http.Client
}

const (
	errServerURL     = usertext.InputError("Enter a Jupyter server URL with HTTPS or a local HTTP address.")
	errServerReply   = usertext.InputError("Invalid Jupyter reply. Check the server address.")
	errServerConnect = usertext.InputError("Cannot reach Jupyter. Check the server and network settings.")
)

func parseServer(route *network.Route, raw string) (*server, error) {
	if len(raw) > 8192 {
		return nil, errServerURL
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.Fragment != "" || u.Opaque != "" {
		return nil, errServerURL
	}
	local := strings.EqualFold(u.Hostname(), "localhost") || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && (u.Scheme != "http" || !local) {
		return nil, errServerURL
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || (len(q) > 0 && (len(q) != 1 || len(q["token"]) != 1 || q.Get("token") == "")) {
		return nil, errServerURL
	}
	var auth string
	if token := q.Get("token"); token != "" {
		if u.User != nil || strings.IndexFunc(token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
			return nil, errServerURL
		}
		auth = "token " + token
	} else if u.User != nil {
		password, ok := u.User.Password()
		if !ok || strings.Contains(u.User.Username(), ":") {
			return nil, errServerURL
		}
		auth = "Basic " + base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+password))
	}
	u.User, u.RawQuery, u.ForceQuery = nil, "", false
	// Browser launch URLs commonly end in /lab or /tree. Preserve Hub prefixes.
	path := strings.TrimRight(u.EscapedPath(), "/")
	for _, suffix := range []string{"/lab", "/tree"} {
		if before, ok := strings.CutSuffix(path, suffix); ok {
			path = before
			break
		}
	}
	u.Path, u.RawPath = "", ""
	client := route.Client(0)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &server{base: u.String() + path + "/api/", host: u.Host, auth: auth, client: client}, nil
}

func (s *server) headers() http.Header {
	h := make(http.Header)
	if s.auth != "" {
		h.Set("Authorization", s.auth)
	}
	return h
}

func (s *server) call(ctx context.Context, method, path string, body, reply any) error {
	ctx, cancel := context.WithTimeout(ctx, defaultStartTimeout)
	defer cancel()
	var b bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&b).Encode(body); err != nil {
			return errServerReply
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, &b)
	if err != nil {
		return errServerURL
	}
	req.Header = s.headers()
	req.Header.Set("Content-Type", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errServerConnect
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusFound:
		return usertext.InputError("Jupyter refused access. Check the URL and token.")
	case http.StatusNotFound:
		if method == http.MethodDelete {
			return nil
		}
		return usertext.InputError("Jupyter could not find this kernel or address.")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return errServerReply
	}
	if reply == nil {
		return nil
	}
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, reply) != nil {
		return errServerReply
	}
	return nil
}

func (s *server) specs(ctx context.Context) ([]Spec, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var result struct {
		Kernelspecs map[string]struct {
			Spec struct {
				DisplayName string `json:"display_name"`
				Language    string
			}
		}
	}
	if err := s.call(ctx, http.MethodGet, "kernelspecs", nil, &result); err != nil {
		return nil, err
	}
	if result.Kernelspecs == nil || len(result.Kernelspecs) > maxSpecEntries {
		return nil, errServerReply
	}
	specs := make([]Spec, 0, len(result.Kernelspecs))
	for name, item := range result.Kernelspecs {
		sp := item.Spec
		if !specNamePattern.MatchString(name) || len(name) > 255 || len(sp.DisplayName) > 512 || len(sp.Language) > 128 || strings.IndexFunc(sp.DisplayName+sp.Language, unicode.IsControl) >= 0 {
			return nil, errServerReply
		}
		specs = append(specs, Spec{Name: name, DisplayName: sp.DisplayName, Language: sp.Language})
	}
	return specs, nil
}

// remoteID is protected by lifeMu. Only kernels created by this core can be
// restarted or deleted. A failed deletion retains the ID for a later retry.
func (k *kernel) deleteRemote() error {
	if k.remoteID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), k.svc.shutdownWait)
	defer cancel()
	if err := k.location.server.call(ctx, http.MethodDelete, "kernels/"+k.remoteID, nil, nil); err != nil {
		return usertext.InputError("Jupyter did not confirm shutdown. Check the server and try again.")
	}
	k.remoteID = ""
	return nil
}
