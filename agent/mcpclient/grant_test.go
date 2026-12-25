package mcpclient

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	captypes "crude/types/capability"
)

// grantFixture is an MCP server, its sign-in server and a company's one.
type grantFixture struct {
	resource, issuer, company *httptest.Server
	// check answers a token request: the OAuth error, or nothing to give access.
	check func(r *http.Request) string
	// proof makes the MCP server want proofs, with this nonce if it has one.
	proof bool
	nonce string

	mu       sync.Mutex
	requests []url.Values // token requests at the sign-in server
	exchange []url.Values // token requests at the company
	schemes  map[string]int
	live     map[string]bool
	proofs   map[string]bool
	expires  int
	faults   []string
}

func (f *grantFixture) fault(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults = append(f.faults, fmt.Sprintf(format, args...))
}

func testIdentity(claims jwt.MapClaims) string {
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("fixture"))
	if err != nil {
		panic(err)
	}
	return token
}

// checkProof reads a proof as a server does.
func (f *grantFixture) checkProof(r *http.Request, address, token string) (nonce string, ok bool) {
	claims := jwt.MapClaims{}
	parsed, err := jwt.NewParser(jwt.WithValidMethods([]string{"ES256"})).ParseWithClaims(r.Header.Get("DPoP"), claims, func(proof *jwt.Token) (any, error) {
		key, _ := proof.Header["jwk"].(map[string]any)
		x, xErr := base64.RawURLEncoding.DecodeString(fmt.Sprint(key["x"]))
		y, yErr := base64.RawURLEncoding.DecodeString(fmt.Sprint(key["y"]))
		if xErr != nil || yErr != nil || key["d"] != nil {
			return nil, fmt.Errorf("bad key")
		}
		return ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
	})
	if err != nil || parsed.Header["typ"] != "dpop+jwt" || claims["htm"] != r.Method || claims["htu"] != address || (claims["ath"] != nil) != (token != "") {
		return "", false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	id := fmt.Sprint(claims["jti"])
	if f.proofs[id] {
		return "", false
	}
	f.proofs[id] = true
	nonce, _ = claims["nonce"].(string)
	return nonce, true
}

func newGrantFixture(t *testing.T) *grantFixture {
	t.Helper()
	f := &grantFixture{schemes: map[string]int{}, live: map[string]bool{}, proofs: map[string]bool{}, expires: 3600, check: func(*http.Request) string { return "" }}
	server := workflowServer(t.TempDir())
	transport := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	f.resource = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/oauth-protected-resource/mcp" {
			workflowWriteJSON(w, map[string]any{"resource": f.resource.URL + "/mcp", "authorization_servers": []string{f.issuer.URL}, "scopes_supported": []string{"read"}})
			return
		}
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		want := "Bearer"
		if f.proof {
			want = "DPoP"
		}
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		f.mu.Lock()
		f.schemes[scheme]++
		live := f.live[token]
		f.mu.Unlock()
		if f.proof && scheme != "" {
			nonce, ok := f.checkProof(r, f.resource.URL+"/mcp", token)
			if !ok {
				f.fault("no valid proof for the MCP server")
			}
			if nonce != f.nonce {
				w.Header().Set("DPoP-Nonce", f.nonce)
				w.Header().Set("WWW-Authenticate", `DPoP error="use_dpop_nonce"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		if scheme != want || !live {
			w.Header().Set("WWW-Authenticate", want+fmt.Sprintf(" resource_metadata=%q", f.resource.URL+"/.well-known/oauth-protected-resource/mcp"))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		transport.ServeHTTP(w, r)
	}))
	f.issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			// Like many servers for programs, it does not name PKCE.
			workflowWriteJSON(w, map[string]any{"issuer": f.issuer.URL, "token_endpoint": f.issuer.URL + "/token", "dpop_signing_alg_values_supported": []string{"ES256"}})
		case "/token":
			_ = r.ParseForm()
			f.mu.Lock()
			f.requests = append(f.requests, r.PostForm)
			token := fmt.Sprintf("access-%d", len(f.requests))
			f.mu.Unlock()
			if refusal := f.check(r); refusal != "" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				workflowWriteJSON(w, map[string]any{"error": refusal, "error_description": "echo " + r.PostForm.Encode()})
				return
			}
			kind := "Bearer"
			if r.Header.Get("DPoP") != "" {
				kind = "DPoP"
				if _, ok := f.checkProof(r, f.issuer.URL+"/token", ""); !ok {
					f.fault("no valid proof for the sign-in server")
				}
			}
			f.mu.Lock()
			f.live[token] = true
			f.mu.Unlock()
			workflowWriteJSON(w, map[string]any{"access_token": token, "token_type": kind, "expires_in": f.expires})
		default:
			http.NotFound(w, r)
		}
	}))
	nonce := ""
	f.company = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			workflowWriteJSON(w, map[string]any{"issuer": f.company.URL, "token_endpoint": f.company.URL + "/token", "authorization_endpoint": f.company.URL + "/authorize", "scopes_supported": []string{"openid", "offline_access"}})
		case "/authorize":
			nonce = r.URL.Query().Get("nonce")
			back, _ := url.Parse(r.URL.Query().Get("redirect_uri"))
			back.RawQuery = url.Values{"code": {"code-1"}, "state": {r.URL.Query().Get("state")}}.Encode()
			http.Redirect(w, r, back.String(), http.StatusFound)
		case "/token":
			_ = r.ParseForm()
			f.mu.Lock()
			f.exchange = append(f.exchange, r.PostForm)
			f.mu.Unlock()
			if r.Header.Get("DPoP") != "" {
				f.fault("the company got a proof")
			}
			switch r.PostForm.Get("grant_type") {
			case "urn:ietf:params:oauth:grant-type:token-exchange":
				workflowWriteJSON(w, map[string]any{"access_token": "permission-for-" + r.PostForm.Get("resource"), "issued_token_type": "urn:ietf:params:oauth:token-type:id-jag", "token_type": "N_A"})
			default:
				ends := time.Now().Add(20 * time.Second) // so close to its end that Crude gets a new one
				if r.PostForm.Get("grant_type") == "refresh_token" {
					ends = time.Now().Add(time.Hour)
				}
				workflowWriteJSON(w, map[string]any{"access_token": "company", "refresh_token": "again", "token_type": "Bearer", "expires_in": 3600,
					"id_token": testIdentity(jwt.MapClaims{"iss": f.company.URL, "aud": "crude-at-work", "sub": "person", "nonce": nonce, "exp": ends.Unix()})})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(func() {
		f.resource.Close()
		f.issuer.Close()
		f.company.Close()
		for _, fault := range f.faults {
			t.Error(fault)
		}
	})
	return f
}

func (f *grantFixture) config(way string) captypes.ConnectionConfig {
	return captypes.ConnectionConfig{ID: "grant", Name: "Fixture", Auth: way, Transport: "http", URL: f.resource.URL + "/mcp", TimeoutSeconds: 5, OAuthClientID: "crude", OAuthIssuer: f.issuer.URL}
}

func (f *grantFixture) asked() []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]url.Values(nil), f.requests...)
}

func grantManager(t *testing.T, config captypes.ConnectionConfig, secrets map[string]string) *Manager {
	t.Helper()
	manager := workflowOAuthManager(t, t.TempDir(), config)
	if len(secrets) > 0 {
		if err := manager.SetSecrets(secrets); err != nil {
			t.Fatal(err)
		}
	}
	return manager
}

func inspect(t *testing.T, manager *Manager) {
	t.Helper()
	if _, err := manager.Call(t.Context(), workflowTool(t, manager, "grant", "inspect"), map[string]any{"message": "hello"}); err != nil {
		t.Fatal(err)
	}
}

func TestServiceSignsInWithItsSecretAndRenews(t *testing.T) {
	f := newGrantFixture(t)
	f.expires = 1 // The library takes a token this short as ended.
	f.check = func(r *http.Request) string {
		if id, secret, ok := r.BasicAuth(); !ok || id != "crude" || secret != "s3cret-value" || r.PostForm.Get("client_secret") != "" {
			return "invalid_client"
		}
		return ""
	}
	config := f.config(captypes.AuthService)
	config.CredentialRef = "secret:KEY"
	manager := grantManager(t, config, map[string]string{"KEY": "s3cret-value"})
	if err := manager.Connect(t.Context(), config.ID); err != nil {
		t.Fatal(err)
	}
	before := len(f.asked())
	inspect(t, manager)
	asked := f.asked()
	if len(asked) <= before {
		t.Fatal("an ended token was used again")
	}
	if last := asked[len(asked)-1]; last.Get("grant_type") != "client_credentials" || last.Get("scope") != "read" || last.Get("resource") != config.URL {
		t.Fatalf("token request = %v", last)
	}
	if f.schemes["DPoP"] != 0 {
		t.Fatal("a server that did not ask for proofs got one")
	}
	if err := manager.SignIn(t.Context(), config.ID); err == nil {
		t.Fatal("a service offered sign-in in the browser")
	}
}

func TestServiceSignsInWithItsPrivateKey(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	text := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded}))
	for name, stored := range map[string]string{"lines": text, "one line": strings.ReplaceAll(text, "\n", " "), "escaped": strings.ReplaceAll(text, "\n", `\n`)} {
		t.Run(name, func(t *testing.T) {
			f := newGrantFixture(t)
			f.check = func(r *http.Request) string {
				claims := jwt.RegisteredClaims{}
				_, err := jwt.ParseWithClaims(r.PostForm.Get("client_assertion"), &claims, func(*jwt.Token) (any, error) { return &key.PublicKey, nil },
					jwt.WithAudience(f.issuer.URL), jwt.WithIssuer("crude"), jwt.WithSubject("crude"), jwt.WithExpirationRequired())
				if err != nil || r.PostForm.Get("client_assertion_type") != assertionJWTBearer || r.PostForm.Get("client_secret") != "" {
					return "invalid_client"
				}
				return ""
			}
			config := f.config(captypes.AuthService)
			config.CredentialRef = "secret:KEY"
			manager := grantManager(t, config, map[string]string{"KEY": stored})
			if err := manager.Connect(t.Context(), config.ID); err != nil {
				t.Fatal(err)
			}
			inspect(t, manager)
		})
	}
}

func TestWorkloadReadsItsIdentityEachTimeAndDoesNotAskTwice(t *testing.T) {
	f := newGrantFixture(t)
	f.check = func(r *http.Request) string {
		if r.PostForm.Get("grant_type") != grantJWTBearer || strings.HasPrefix(r.PostForm.Get("assertion"), "wrong") {
			return "invalid_grant"
		}
		return ""
	}
	file := filepath.Join(t.TempDir(), "token")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	config := f.config(captypes.AuthWorkload)
	config.IdentityToken = "file:" + file
	manager := grantManager(t, config, nil)

	write("wrong-identity-canary")
	err := manager.Connect(t.Context(), config.ID)
	state := workflowState(t, manager, config.ID)
	if err == nil || len(f.asked()) != 1 || state.State != "failed" {
		t.Fatalf("a refused identity: %v, %d requests, state %q", err, len(f.asked()), state.State)
	}
	if text := err.Error() + state.Error; strings.Contains(text, "canary") || !strings.Contains(text, "identity token") {
		t.Fatalf("the error shows the token or gives no next step: %q", text)
	}

	write(testIdentity(jwt.MapClaims{"exp": time.Now().Add(-time.Hour).Unix()}))
	if err := manager.Connect(t.Context(), config.ID); err == nil || !strings.Contains(err.Error(), "ended at") || len(f.asked()) != 1 {
		t.Fatalf("an old identity went to the server: %v", err)
	}

	write("right-identity")
	if err := manager.Connect(t.Context(), config.ID); err != nil {
		t.Fatal(err)
	}
	inspect(t, manager)
	if last := f.asked()[1]; last.Get("assertion") != "right-identity" || last.Get("client_id") != "crude" {
		t.Fatalf("token request = %v", last)
	}
}

func TestCompanySignInLastsAndNeedsThePersonOnce(t *testing.T) {
	f := newGrantFixture(t)
	f.check = func(r *http.Request) string {
		if r.PostForm.Get("assertion") != "permission-for-"+f.resource.URL+"/mcp" {
			return "invalid_grant"
		}
		return ""
	}
	config := f.config(captypes.AuthCompany)
	config.IdentityIssuer, config.IdentityClientID = f.company.URL, "crude-at-work"
	manager := grantManager(t, config, nil)
	if err := manager.Connect(t.Context(), config.ID); err == nil || workflowState(t, manager, config.ID).State != "needs sign-in" {
		t.Fatalf("a new company connection does not ask for sign-in: %v", err)
	}
	completeOAuth(t, manager, config.ID)
	inspect(t, manager)
	// The first identity ends soon, so the connection already got a new one.
	grants := []string{}
	for _, form := range f.exchange {
		grants = append(grants, form.Get("grant_type"))
	}
	if got := strings.Join(grants, " "); got != "authorization_code refresh_token urn:ietf:params:oauth:grant-type:token-exchange" {
		t.Fatalf("the company was asked for %s", got)
	}
	if err := manager.Disconnect(config.ID); err != nil {
		t.Fatal(err)
	}
	if err := manager.Connect(t.Context(), config.ID); err != nil {
		t.Fatalf("the sign-in was lost: %v", err)
	}
	inspect(t, manager)
	if err := manager.SignOut(config.ID); err != nil {
		t.Fatal(err)
	}
	if err := manager.Connect(t.Context(), config.ID); err == nil {
		t.Fatal("the connection works after Sign out")
	}
}

func TestProofsGoOnlyToAServerThatAsks(t *testing.T) {
	for _, nonce := range []string{"", "server-nonce"} {
		t.Run("nonce="+nonce, func(t *testing.T) {
			f := newGrantFixture(t)
			f.proof, f.nonce = true, nonce
			config := f.config(captypes.AuthService)
			config.CredentialRef = "secret:KEY"
			manager := grantManager(t, config, map[string]string{"KEY": "s3cret-value"})
			if err := manager.Connect(t.Context(), config.ID); err != nil {
				t.Fatal(err)
			}
			inspect(t, manager)
			if f.schemes["Bearer"] != 0 || f.schemes["DPoP"] < 3 {
				t.Fatalf("requests by scheme = %v", f.schemes)
			}
		})
	}
}

func TestGrantSettingsNameWhatIsMissing(t *testing.T) {
	base := captypes.ConnectionConfig{ID: "a", Name: "A", Transport: "http", URL: "https://mcp.example.test/mcp", OAuthClientID: "crude", OAuthIssuer: "https://id.example.test"}
	for name, edit := range map[string]func(*captypes.ConnectionConfig){
		"no way":            func(c *captypes.ConnectionConfig) { c.Auth = "magic" },
		"service secret":    func(c *captypes.ConnectionConfig) { c.Auth = captypes.AuthService },
		"pasted secret":     func(c *captypes.ConnectionConfig) { c.Auth, c.CredentialRef = captypes.AuthService, "s3cret" },
		"workload token":    func(c *captypes.ConnectionConfig) { c.Auth = captypes.AuthWorkload },
		"pasted token":      func(c *captypes.ConnectionConfig) { c.Auth, c.IdentityToken = captypes.AuthWorkload, "eyJhbGciOi" },
		"relative file":     func(c *captypes.ConnectionConfig) { c.Auth, c.IdentityToken = captypes.AuthWorkload, "file:token" },
		"company address":   func(c *captypes.ConnectionConfig) { c.Auth = captypes.AuthCompany },
		"identity, browser": func(c *captypes.ConnectionConfig) { c.Auth, c.IdentityToken = captypes.AuthBrowser, "secret:A" },
	} {
		config := base
		edit(&config)
		if err := Validate(config); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
