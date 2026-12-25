package mcphost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"crude/agent/provider"
)

// geminiRedirects are the addresses that Gemini on the web registers.
var geminiRedirects = []string{
	"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-1",
	"https://oauth-redirect-sandbox.googleusercontent.com/r/user_bound_custom-mcp-1",
	"https://oauth-redirect-test.googleusercontent.com/r/user_bound_custom-mcp-1",
	"https://oauth-redirect.googleusercontent.com/a/user_bound_custom-mcp-1",
	"https://oauth-redirect-sandbox.googleusercontent.com/a/user_bound_custom-mcp-1",
	"https://oauth-redirect-test.googleusercontent.com/a/user_bound_custom-mcp-1",
}

const publicHost = "crude.example"

// webApp signs in to the server as a web app does through a tunnel: each
// request names the outside address, and the app follows what the server says.
type webApp struct {
	t      *testing.T
	listen string
	server map[string]any // the server's metadata
	client map[string]any // the app's registration
	secret string         // the PKCE verifier
}

func (a *webApp) do(method, address string, header http.Header, body io.Reader) *http.Response {
	a.t.Helper()
	local := strings.Replace(address, "https://"+publicHost, "http://"+a.listen, 1)
	request, err := http.NewRequest(method, local, body)
	if err != nil {
		a.t.Fatal(err)
	}
	for name, values := range header {
		request.Header[name] = values
	}
	request.Host = publicHost
	request.Header.Set("X-Forwarded-Proto", "https")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(func() { _ = response.Body.Close() })
	return response
}

func (a *webApp) json(response *http.Response, status int) map[string]any {
	a.t.Helper()
	raw, _ := io.ReadAll(response.Body)
	if response.StatusCode != status {
		a.t.Fatalf("%s %s = %d %s", response.Request.Method, response.Request.URL.Path, response.StatusCode, raw)
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		a.t.Fatalf("%s: %v in %s", response.Request.URL.Path, err, raw)
	}
	return out
}

func (a *webApp) form(address string, values url.Values, status int) map[string]any {
	a.t.Helper()
	return a.json(a.do(http.MethodPost, address, http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}, strings.NewReader(values.Encode())), status)
}

// discover does what an app does before the person sees anything.
func discover(t *testing.T, address provider.DrivenAddress, method string) *webApp {
	t.Helper()
	a := &webApp{t: t, listen: address.Listen, secret: strings.Repeat("verifier-", 6)}
	challenge := ""
	for _, probe := range []string{http.MethodHead, http.MethodPost} {
		response := a.do(probe, "https://"+publicHost+"/mcp", nil, nil)
		challenge = response.Header.Get("WWW-Authenticate")
		if response.StatusCode != http.StatusUnauthorized || !strings.HasPrefix(challenge, "Bearer ") {
			t.Fatalf("%s without a token = %d %q", probe, response.StatusCode, challenge)
		}
	}
	found := regexp.MustCompile(`resource_metadata="([^"]+)"`).FindStringSubmatch(challenge)
	if found == nil {
		t.Fatalf("the challenge names no metadata: %q", challenge)
	}
	resource := a.json(a.do(http.MethodGet, found[1], nil, nil), http.StatusOK)
	if resource["resource"] != "https://"+publicHost+"/mcp" {
		t.Fatalf("resource = %v", resource["resource"])
	}
	issuer := resource["authorization_servers"].([]any)[0].(string)
	a.server = a.json(a.do(http.MethodGet, issuer+"/.well-known/oauth-authorization-server", nil, nil), http.StatusOK)
	if a.server["issuer"] != issuer {
		t.Fatalf("issuer = %v, want %s", a.server["issuer"], issuer)
	}
	registration, _ := json.Marshal(map[string]any{
		"client_name": "Gemini", "redirect_uris": geminiRedirects, "token_endpoint_auth_method": method,
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
	})
	a.client = a.json(a.do(http.MethodPost, a.server["registration_endpoint"].(string), http.Header{"Content-Type": {"application/json"}}, bytes.NewReader(registration)), http.StatusCreated)
	if len(a.client["redirect_uris"].([]any)) != len(geminiRedirects) || a.client["token_endpoint_auth_method"] != method {
		t.Fatalf("registration = %v", a.client)
	}
	return a
}

func (a *webApp) request(state string) url.Values {
	proof := sha256.Sum256([]byte(a.secret))
	return url.Values{
		"response_type": {"code"}, "client_id": {a.client["client_id"].(string)}, "redirect_uri": {geminiRedirects[0]},
		"state": {state}, "code_challenge": {base64.RawURLEncoding.EncodeToString(proof[:])}, "code_challenge_method": {"S256"},
		"resource": {"https://" + publicHost + "/mcp"}, "scope": {"crude"},
	}
}

var (
	hiddenField = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)
	wayBack     = regexp.MustCompile(`http-equiv="refresh" content="0;url=([^"]+)"`)
)

// person opens the sign-in page and answers it with the fields of the page.
func (a *webApp) person(state, answer, key string) (status int, page string, back *url.URL) {
	a.t.Helper()
	first := a.do(http.MethodGet, a.server["authorization_endpoint"].(string)+"?"+a.request(state).Encode(), http.Header{"Accept": {"text/html"}}, nil)
	raw, _ := io.ReadAll(first.Body)
	if first.StatusCode != http.StatusOK || !strings.Contains(string(raw), "Gemini") {
		a.t.Fatalf("sign-in page = %d %s", first.StatusCode, raw)
	}
	if policy := first.Header.Get("Content-Security-Policy"); strings.Contains(policy, "form-action") || !strings.Contains(policy, "frame-ancestors 'none'") {
		a.t.Fatalf("policy of the page = %q", policy)
	}
	fields := url.Values{"answer": {answer}, "access_key": {key}}
	for _, field := range hiddenField.FindAllStringSubmatch(string(raw), -1) {
		fields.Set(field[1], html.UnescapeString(field[2]))
	}
	second := a.do(http.MethodPost, a.server["authorization_endpoint"].(string), http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}, strings.NewReader(fields.Encode()))
	raw, _ = io.ReadAll(second.Body)
	if found := wayBack.FindStringSubmatch(string(raw)); found != nil {
		back, _ = url.Parse(html.UnescapeString(found[1]))
	}
	return second.StatusCode, string(raw), back
}

func (a *webApp) exchange(code string) url.Values {
	values := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {geminiRedirects[0]},
		"client_id": {a.client["client_id"].(string)}, "code_verifier": {a.secret},
	}
	if secret, ok := a.client["client_secret"].(string); ok {
		values.Set("client_secret", secret)
	}
	return values
}

// signIn returns the tokens of a finished sign-in.
func (a *webApp) signIn() map[string]any {
	a.t.Helper()
	_, page, back := a.person("state", "allow", testKey)
	if back == nil {
		a.t.Fatalf("the sign-in did not go back to the app: %s", page)
	}
	return a.form(a.server["token_endpoint"].(string), a.exchange(back.Query().Get("code")), http.StatusOK)
}

type bearer string

func (b bearer) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(request)
}

func connectWith(address provider.DrivenAddress, token string) (*mcp.ClientSession, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "Gemini", Version: "1"}, nil)
	return client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: "http://" + address.Listen + "/mcp", MaxRetries: -1, HTTPClient: &http.Client{Transport: bearer(token)},
	}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
}

// A web app finds the sign-in by itself, the person enters the MCP address one
// time, and the app then drives the agent with its token.
func TestWebAppSignsInAndDrivesTheAgent(t *testing.T) {
	for _, method := range []string{"none", "client_secret_post"} {
		t.Run(method, func(t *testing.T) {
			_, address := newTestHost(t)
			app := discover(t, address, method)
			state := strings.Repeat("aZ0-_.~/+=&%", 120)
			status, page, back := app.person(state, "allow", " https://"+publicHost+"/mcp/"+testKey+"/ ")
			if back == nil {
				t.Fatalf("answer = %d %s", status, page)
			}
			if got := back.Query(); got.Get("state") != state || got.Get("iss") != "https://"+publicHost || !strings.HasPrefix(back.String(), geminiRedirects[0]+"?") {
				t.Fatalf("the app got %s", back)
			}
			code := back.Query().Get("code")
			endpoint := app.server["token_endpoint"].(string)
			wrong := app.exchange(code)
			wrong.Set("code_verifier", "another verifier")
			app.form(endpoint, wrong, http.StatusBadRequest)
			tokens := app.form(endpoint, app.exchange(code), http.StatusOK)
			if used := app.form(endpoint, app.exchange(code), http.StatusBadRequest); used["error"] != "invalid_grant" {
				t.Fatalf("a code worked twice: %v", used)
			}
			again := app.exchange("")
			again.Set("grant_type", "refresh_token")
			again.Set("refresh_token", tokens["refresh_token"].(string))
			fresh := app.form(endpoint, again, http.StatusOK)
			if fresh["refresh_token"] != tokens["refresh_token"] {
				t.Fatal("the refresh token changed; Gemini keeps the first one")
			}

			run := startRun(t, "gemini", "hello", echoTool)
			session, err := connectWith(address, fresh["access_token"].(string))
			if err != nil {
				t.Fatal(err)
			}
			if got := callTool(t, context.Background(), session, "read_file", map[string]any{"path": "a.txt"}); !strings.Contains(got, "read_file read a.txt") {
				t.Fatalf("tool result = %q", got)
			}
			_ = session.Close()
			run.end(t)
		})
	}
}

func TestSignInAsksForTheAccountsOwnKey(t *testing.T) {
	h, address := newTestHost(t)
	h.timing.wrongKeyWait = time.Millisecond
	app := discover(t, address, "none")
	for _, key := range []string{"", "wrong-key-wrong-key-wrong"} {
		status, page, back := app.person("s", "allow", key)
		if back != nil || status != http.StatusUnauthorized || !strings.Contains(page, `role="alert"`) || !strings.Contains(page, `name="access_key"`) {
			t.Fatalf("key %q: %d back=%v", key, status, back)
		}
	}
	if _, _, back := app.person("s", "deny", ""); back == nil || back.Query().Get("error") != "access_denied" || back.Query().Get("state") != "s" {
		t.Fatalf("Cancel sent the app %v", back)
	}
	// An address that the app did not register gets no answer at all.
	stolen := app.request("s")
	stolen.Set("redirect_uri", "https://attacker.example/r")
	response := app.do(http.MethodGet, app.server["authorization_endpoint"].(string)+"?"+stolen.Encode(), nil, nil)
	raw, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusBadRequest || strings.Contains(string(raw), "attacker") {
		t.Fatalf("an unknown address = %d %s", response.StatusCode, raw)
	}
}

func TestSignInEndsWithRevokeAndWithANewKey(t *testing.T) {
	h, address := newTestHost(t)
	app := discover(t, address, "none")
	works := func(tokens map[string]any) bool {
		response := app.do(http.MethodHead, "https://"+publicHost+"/mcp", http.Header{"Authorization": {"Bearer " + tokens["access_token"].(string)}}, nil)
		return response.StatusCode == http.StatusOK
	}
	first, second := app.signIn(), app.signIn()
	if !works(first) || !works(second) {
		t.Fatal("a new sign-in does not work")
	}
	response := app.do(http.MethodPost, app.server["revocation_endpoint"].(string), http.Header{"Content-Type": {"application/x-www-form-urlencoded"}},
		strings.NewReader(url.Values{"token": {first["refresh_token"].(string)}, "client_id": {app.client["client_id"].(string)}}.Encode()))
	if response.StatusCode != http.StatusOK || works(first) || !works(second) {
		t.Fatalf("after revoke: %d first=%v second=%v", response.StatusCode, works(first), works(second))
	}
	// A refresh token is no access token.
	if works(map[string]any{"access_token": second["refresh_token"]}) {
		t.Fatal("a refresh token opened the server")
	}
	err := h.Configure(map[string]provider.Account{"acct": {
		ID: "acct", APIKey: "another-access-key-0123456789", ProviderID: provider.DrivenTemplateID,
		Connection: provider.Template{APIStandard: provider.DrivenProtocolID, ProviderURL: address.String()},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if works(second) {
		t.Fatal("a sign-in still works after the access key changed")
	}
}

func TestRegistrationRefusesUnsafeAddresses(t *testing.T) {
	for address, want := range map[string]bool{
		"https://app.example/back": true, "http://127.0.0.1:8080/back": true, "http://localhost/back": true, "cursor://anysphere.mcp/oauth": true,
		"http://app.example/back": false, "javascript:alert(1)": false, "data:text/html,x": false, "https://app.example/#part": false, "/back": false, "": false,
	} {
		if got := safeRedirect(address); got != want {
			t.Errorf("safeRedirect(%q) = %v", address, got)
		}
	}
}

// The address with the key needs no sign-in, so a wrong key must not send the
// app into one, and a person who opens the address sees a page.
func TestKeyAddressNeedsNoSignIn(t *testing.T) {
	_, address := newTestHost(t)
	get := func(target, accept string) (*http.Response, string) {
		request, _ := http.NewRequest(http.MethodGet, target, nil)
		request.Header.Set("Accept", accept)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		raw, _ := io.ReadAll(response.Body)
		return response, string(raw)
	}
	wrong, _ := get(address.Endpoint("wrong-key-wrong-key-wrong"), "application/json, text/event-stream")
	if wrong.StatusCode != http.StatusUnauthorized || wrong.Header.Get("WWW-Authenticate") != "" {
		t.Fatalf("wrong key = %d %v", wrong.StatusCode, wrong.Header)
	}
	page, body := get(address.Endpoint(testKey), "text/html,application/xhtml+xml")
	if page.StatusCode != http.StatusOK || !strings.Contains(body, "MCP server works") {
		t.Fatalf("a browser got %d %s", page.StatusCode, body)
	}
}
