package mcphost

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Web apps sign in to an MCP server with OAuth 2.1: they read the server's
// metadata, register themselves, send the person to a page of the server and
// get tokens (MCP authorization, RFC 9728, 8414, 7591, 7636). The person proves
// that the server is theirs with the access key of the MCP client account.
//
// Nothing that the server hands out is stored: client IDs and tokens carry
// their facts and a signature. Tokens are signed with the account's access key,
// so a new access key ends every sign-in of the account at once.

const (
	pathMCP           = "/mcp"
	pathResource      = "/.well-known/oauth-protected-resource"
	pathServer        = "/.well-known/oauth-authorization-server"
	pathOpenID        = "/.well-known/openid-configuration"
	pathRegister      = "/oauth/register"
	pathAuthorize     = "/oauth/authorize"
	pathToken         = "/oauth/token"
	pathRevoke        = "/oauth/revoke"
	oauthScope        = "crude"
	codeLifetime      = 5 * time.Minute
	accessLifetime    = time.Hour
	maxOAuthBody      = 64 << 10
	maxRedirectURIs   = 32
	methodNone        = "none"
	methodSecretPost  = "client_secret_post"
	methodSecretBasic = "client_secret_basic"
)

// oauth is the sign-in server of the host.
type oauth struct {
	h *Host

	mu sync.Mutex
	// used are the codes that a client exchanged, until they expire.
	used map[string]time.Time
}

// oauthClient are the facts in a client ID.
type oauthClient struct {
	Name string `json:"n,omitempty"`
	// Redirects are short digests of the client's redirect addresses.
	Redirects []string `json:"r"`
	Method    string   `json:"m,omitempty"`
}

// grant are the facts in a code or a token.
type grant struct {
	Kind    string `json:"k"` // "code", "access" or "refresh"
	Account string `json:"a"`
	ID      string `json:"i"`
	Client  string `json:"c"` // digest of the client ID
	Expires int64  `json:"e,omitempty"`
	// Redirect and Challenge bind a code to the request that asked for it.
	Redirect  string `json:"r,omitempty"`
	Challenge string `json:"h,omitempty"`
}

func digest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return base64.RawURLEncoding.EncodeToString(sum[:9])
}

func mac(key []byte, text string) string {
	sum := hmac.New(sha256.New, key)
	sum.Write([]byte(text))
	return base64.RawURLEncoding.EncodeToString(sum.Sum(nil)[:24])
}

// seal returns value and its signature as one word.
func seal(key []byte, value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	text := base64.RawURLEncoding.EncodeToString(raw)
	return text + "." + mac(key, text)
}

func unseal(key []byte, sealed string, value any) bool {
	text, signature, ok := strings.Cut(sealed, ".")
	if !ok || subtle.ConstantTimeCompare([]byte(mac(key, text)), []byte(signature)) != 1 {
		return false
	}
	return peek(text, value)
}

func peek(text string, value any) bool {
	raw, err := base64.RawURLEncoding.DecodeString(text)
	return err == nil && json.Unmarshal(raw, value) == nil
}

func (a *account) tokenKey() []byte {
	sum := sha256.Sum256([]byte("crude mcp token\n" + a.id + "\n" + a.key))
	return sum[:]
}

// accountByToken returns the account that a token of kind belongs to.
func (o *oauth) accountByToken(address, token, kind string) (*account, grant) {
	text, _, ok := strings.Cut(token, ".")
	var facts grant
	if !ok || !peek(text, &facts) || facts.Kind != kind {
		return nil, grant{}
	}
	a := o.h.account(facts.Account)
	if a == nil || a.address.Listen != address {
		return nil, grant{}
	}
	if !unseal(a.tokenKey(), token, &facts) || facts.Expires != 0 && time.Now().Unix() >= facts.Expires {
		return nil, grant{}
	}
	if slices.Contains(o.h.store.account(a.id).Revoked, facts.ID) {
		return nil, grant{}
	}
	return a, facts
}

// publicBase is the address of the server as the app reaches it, without a
// path. A tunnel or a proxy names the outside address in the request.
func (h *Host) publicBase(address string, r *http.Request) string {
	host := firstText(firstOf(r.Header.Get("X-Forwarded-Host")), r.Host)
	scheme := firstOf(r.Header.Get("X-Forwarded-Proto"))
	if scheme == "" {
		scheme = "http"
		if r.TLS != nil {
			scheme = "https"
		}
	}
	if isLoopback(host) && scheme == "http" {
		// The proxy did not say, but the person can have told Crude.
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, a := range h.accounts {
			if a.address.Listen == address && a.address.PublicURL != "" {
				return a.address.PublicURL
			}
		}
	}
	return scheme + "://" + host
}

func firstOf(list string) string {
	first, _, _ := strings.Cut(list, ",")
	return strings.TrimSpace(first)
}

func isLoopback(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}

// serve answers the sign-in requests of apps. It reports whether r is one.
func (o *oauth) serve(address string, w http.ResponseWriter, r *http.Request) bool {
	base := o.h.publicBase(address, r)
	path := strings.TrimRight(r.URL.Path, "/")
	switch {
	case path == pathResource || path == pathResource+pathMCP:
		writeJSON(w, http.StatusOK, map[string]any{
			"resource": base + pathMCP, "resource_name": "Crude",
			"authorization_servers": []string{base}, "bearer_methods_supported": []string{"header"},
			"scopes_supported": []string{oauthScope},
		})
	case path == pathServer || path == pathServer+pathMCP || path == pathOpenID || path == pathOpenID+pathMCP || path == pathMCP+pathOpenID:
		writeJSON(w, http.StatusOK, map[string]any{
			"issuer":                 base,
			"authorization_endpoint": base + pathAuthorize, "token_endpoint": base + pathToken,
			"registration_endpoint": base + pathRegister, "revocation_endpoint": base + pathRevoke,
			"response_types_supported": []string{"code"}, "response_modes_supported": []string{"query"},
			"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
			"code_challenge_methods_supported":               []string{"S256"},
			"token_endpoint_auth_methods_supported":          []string{methodNone, methodSecretPost, methodSecretBasic},
			"revocation_endpoint_auth_methods_supported":     []string{methodNone, methodSecretPost, methodSecretBasic},
			"scopes_supported":                               []string{oauthScope},
			"authorization_response_iss_parameter_supported": true,
		})
	case path == pathRegister:
		o.register(w, r)
	case path == pathAuthorize:
		o.authorize(address, base, w, r)
	case path == pathToken:
		o.token(address, w, r)
	case path == pathRevoke:
		o.revoke(address, w, r)
	default:
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func oauthError(w http.ResponseWriter, status int, code, text string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": text})
}

// register gives an app a client ID (RFC 7591). The ID holds the facts, so a
// registration costs Crude nothing and never expires.
func (o *oauth) register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "Use POST.")
		return
	}
	var request map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxOAuthBody)).Decode(&request); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "Send the client metadata as a JSON object.")
		return
	}
	redirects, _ := request["redirect_uris"].([]any)
	if len(redirects) == 0 || len(redirects) > maxRedirectURIs {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "Name at least one redirect address.")
		return
	}
	client := oauthClient{Method: methodNone}
	for _, value := range redirects {
		redirect, _ := value.(string)
		if !safeRedirect(redirect) {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "A redirect address must use https, or http on this computer.")
			return
		}
		client.Redirects = append(client.Redirects, digest(redirect))
	}
	name, _ := request["client_name"].(string)
	client.Name = clip(plainLine(name), 64)
	if method, ok := request["token_endpoint_auth_method"].(string); ok && method != "" {
		if method != methodNone && method != methodSecretPost && method != methodSecretBasic {
			method = methodSecretPost
		}
		client.Method = method
	} else {
		client.Method = methodSecretBasic // the default of RFC 7591
	}
	id := seal(o.secret(), client)
	response := map[string]any{}
	for _, field := range []string{"client_name", "client_uri", "logo_uri", "contacts", "tos_uri", "policy_uri", "software_id", "software_version", "application_type"} {
		if value, ok := request[field]; ok {
			response[field] = value
		}
	}
	response["client_id"] = id
	response["client_id_issued_at"] = time.Now().Unix()
	response["redirect_uris"] = redirects
	response["grant_types"] = []string{"authorization_code", "refresh_token"}
	response["response_types"] = []string{"code"}
	response["token_endpoint_auth_method"] = client.Method
	response["scope"] = oauthScope
	if client.Method != methodNone {
		response["client_secret"] = o.clientSecret(id)
		response["client_secret_expires_at"] = 0
	}
	writeJSON(w, http.StatusCreated, response)
}

// secret signs the client IDs. It stays the same as long as Crude keeps its
// MCP data.
func (o *oauth) secret() []byte { return o.h.store.secret() }

func (o *oauth) clientSecret(id string) string { return mac(o.secret(), "secret\n"+id) }

// safeRedirect reports whether the server may send a browser to address: a web
// address over TLS, a program on this computer, or an installed app with an
// address scheme of its own.
func safeRedirect(address string) bool {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme == "" || parsed.Fragment != "" {
		return false
	}
	switch parsed.Scheme {
	case "https":
		return parsed.Host != ""
	case "http":
		return isLoopback(parsed.Host)
	case "javascript", "data", "vbscript", "file", "blob", "about", "view-source", "filesystem":
		return false
	}
	return true
}

func plainLine(text string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, text))
}

// signIn is a checked request of an app for access.
type signIn struct {
	client      oauthClient
	clientID    string
	redirect    string
	state       string
	challenge   string
	resourceKey string // the access key in the address that the app uses
}

func (o *oauth) readSignIn(values url.Values) (request signIn, problem string) {
	request = signIn{
		clientID: values.Get("client_id"), redirect: values.Get("redirect_uri"),
		state: values.Get("state"), challenge: values.Get("code_challenge"),
	}
	if !unseal(o.secret(), request.clientID, &request.client) {
		return request, "This app is not registered with this Crude server. Remove the app and add it again."
	}
	if !slices.Contains(request.client.Redirects, digest(request.redirect)) || !safeRedirect(request.redirect) {
		return request, "The app asked for an address that it did not register. Remove the app and add it again."
	}
	if resource, err := url.Parse(values.Get("resource")); err == nil {
		request.resourceKey = strings.Trim(strings.TrimPrefix(resource.Path, pathMCP), "/")
	}
	return request, ""
}

// authorize shows the page on which the person lets an app in.
func (o *oauth) authorize(address, base string, w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxOAuthBody)
	if err := r.ParseForm(); err != nil {
		signInProblem(w, http.StatusBadRequest, "Crude cannot read this request. Start again in the app.")
		return
	}
	request, problem := o.readSignIn(r.Form)
	if problem != "" {
		signInProblem(w, http.StatusBadRequest, problem)
		return
	}
	back := func(values url.Values) {
		if request.state != "" {
			values.Set("state", request.state)
		}
		values.Set("iss", base)
		address := request.redirect
		if strings.Contains(address, "?") {
			address += "&"
		} else {
			address += "?"
		}
		signInDone(w, address+values.Encode())
	}
	if r.Form.Get("response_type") != "code" {
		back(url.Values{"error": {"unsupported_response_type"}})
		return
	}
	if request.challenge == "" || r.Form.Get("code_challenge_method") != "S256" {
		back(url.Values{"error": {"invalid_request"}, "error_description": {"Use PKCE with S256."}})
		return
	}
	known := o.h.accountByKey(address, request.resourceKey)
	if r.Method != http.MethodPost {
		signInPage(w, http.StatusOK, request, r.Form, known == nil, "")
		return
	}
	if r.PostForm.Get("answer") != "allow" {
		back(url.Values{"error": {"access_denied"}})
		return
	}
	a := known
	if a == nil {
		a = o.h.accountByKey(address, keyIn(r.PostForm.Get("access_key")))
	}
	if a == nil {
		time.Sleep(o.h.timing.wrongKeyWait)
		signInPage(w, http.StatusUnauthorized, request, r.Form, true, "This is not the MCP address or the access key of an MCP client account. Check it and try again.")
		return
	}
	o.h.info("app_allowed", "account", a.id, "app", request.client.Name)
	back(url.Values{"code": {seal(a.tokenKey(), grant{
		Kind: "code", Account: a.id, ID: randomID(), Client: digest(request.clientID),
		Expires: time.Now().Add(codeLifetime).Unix(), Redirect: digest(request.redirect), Challenge: request.challenge,
	})}})
}

// keyIn returns the access key in what the person entered: the key, or the
// whole MCP address.
func keyIn(text string) string {
	text = strings.Trim(strings.TrimSpace(text), "/")
	if at := strings.LastIndex(text, pathMCP+"/"); at >= 0 {
		text = text[at+len(pathMCP)+1:]
	}
	return text
}

func randomID() string {
	var raw [9]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

// readClient checks the client of a token or a revocation request.
func (o *oauth) readClient(w http.ResponseWriter, r *http.Request) (string, bool) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "Use POST.")
		return "", false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxOAuthBody)
	if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind == "application/json" {
		var fields map[string]string
		if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
			oauthError(w, http.StatusBadRequest, "invalid_request", "Crude cannot read this request.")
			return "", false
		}
		r.PostForm = url.Values{}
		for name, value := range fields {
			r.PostForm.Set(name, value)
		}
	} else if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "Crude cannot read this request.")
		return "", false
	}
	id, secret := r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	if user, password, ok := r.BasicAuth(); ok {
		if plain, err := url.QueryUnescape(user); err == nil {
			user = plain
		}
		if plain, err := url.QueryUnescape(password); err == nil {
			password = plain
		}
		id, secret = user, password
	}
	var client oauthClient
	valid := unseal(o.secret(), id, &client)
	if valid && (client.Method != methodNone || secret != "") {
		valid = subtle.ConstantTimeCompare([]byte(secret), []byte(o.clientSecret(id))) == 1
	}
	if !valid {
		w.Header().Set("WWW-Authenticate", `Basic realm="crude"`)
		oauthError(w, http.StatusUnauthorized, "invalid_client", "This app is not registered with this Crude server.")
		return "", false
	}
	return id, true
}

// token exchanges a code for tokens, or a refresh token for a new access token.
// The refresh token stays the same: some apps, Gemini among them, keep the
// first one for good.
func (o *oauth) token(address string, w http.ResponseWriter, r *http.Request) {
	id, ok := o.readClient(w, r)
	if !ok {
		return
	}
	refused := func(text string) { oauthError(w, http.StatusBadRequest, "invalid_grant", text) }
	var a *account
	var facts grant
	refresh := ""
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		a, facts = o.accountByToken(address, r.PostForm.Get("code"), "code")
		if a == nil || facts.Client != digest(id) || facts.Redirect != digest(r.PostForm.Get("redirect_uri")) {
			refused("The code is not valid now. Connect again.")
			return
		}
		proof := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(proof[:])), []byte(strings.TrimRight(facts.Challenge, "="))) != 1 {
			refused("The proof does not fit the code. Connect again.")
			return
		}
		if !o.useCode(facts) {
			refused("The code was used before. Connect again.")
			return
		}
	case "refresh_token":
		refresh = r.PostForm.Get("refresh_token")
		a, facts = o.accountByToken(address, refresh, "refresh")
		if a == nil || facts.Client != digest(id) {
			refused("The sign-in ended. Connect again.")
			return
		}
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "Use authorization_code or refresh_token.")
		return
	}
	issue := func(kind string, expires int64) string {
		return seal(a.tokenKey(), grant{Kind: kind, Account: a.id, ID: facts.ID, Client: facts.Client, Expires: expires})
	}
	if refresh == "" {
		refresh = issue("refresh", 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": issue("access", time.Now().Add(accessLifetime).Unix()), "token_type": "Bearer",
		"expires_in": int(accessLifetime.Seconds()), "refresh_token": refresh, "scope": oauthScope,
	})
}

// useCode reports whether a code is new, and remembers it.
func (o *oauth) useCode(facts grant) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := time.Now()
	for id, expires := range o.used {
		if now.After(expires) {
			delete(o.used, id)
		}
	}
	if _, used := o.used[facts.ID]; used {
		return false
	}
	if o.used == nil {
		o.used = map[string]time.Time{}
	}
	o.used[facts.ID] = time.Unix(facts.Expires, 0).Add(time.Minute)
	return true
}

// revoke ends the sign-in of a token (RFC 7009). It tells nothing about a token
// that it does not know.
func (o *oauth) revoke(address string, w http.ResponseWriter, r *http.Request) {
	id, ok := o.readClient(w, r)
	if !ok {
		return
	}
	token := r.PostForm.Get("token")
	for _, kind := range []string{"refresh", "access"} {
		if a, facts := o.accountByToken(address, token, kind); a != nil && facts.Client == digest(id) {
			o.h.store.update(a.id, func(stored *storedAccount) { stored.Revoked = append(stored.Revoked, facts.ID) })
			break
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}
