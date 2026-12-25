package mcpclient

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"

	captypes "crude/types/capability"
)

const (
	grantJWTBearer     = "urn:ietf:params:oauth:grant-type:jwt-bearer"
	assertionJWTBearer = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"
	maxIdentityToken   = 64 << 10
)

// grantAccess signs a connection in without a person at each sign-in: with the
// key of a service, the identity of a workload, or the person's company
// account. It asks for a new access token when the old one ends.
type grantAccess struct {
	manager  *Manager
	config   captypes.ConnectionConfig
	lifetime context.Context
	client   *http.Client
	proofs   *tokenProofs
	// identity returns the token that proves who asks. A service has none.
	identity func(context.Context) (string, error)
	// remember keeps an access token out of errors and logs.
	remember func(*oauth2.Token)

	attemptMu sync.Mutex
	scopes    []string

	mu     sync.Mutex
	source oauth2.TokenSource
	failed error
}

func (g *grantAccess) TokenSource(context.Context) (oauth2.TokenSource, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.source == nil {
		return nil, nil
	}
	return g.source, nil
}

// Authorize gets an access token after the server refused a request. The
// request did nothing yet, so it can go again. A sign-in server that refuses
// is not asked again, in this or another way, until the next Connect.
func (g *grantAccess) Authorize(ctx context.Context, request *http.Request, response *http.Response) error {
	g.attemptMu.Lock()
	defer g.attemptMu.Unlock()
	params := bearerChallenge(response)
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxTokenReply))
	_ = response.Body.Close()
	g.mu.Lock()
	failed, current := g.failed, g.source
	g.mu.Unlock()
	if failed != nil {
		return failed
	}
	more := false
	if response.StatusCode == http.StatusForbidden {
		if params["error"] != "insufficient_scope" {
			return errors.New("MCP server denied access")
		}
		for _, scope := range challengedScopes(params["scope"]) {
			if !slices.Contains(g.scopes, scope) {
				g.scopes, more = append(g.scopes, scope), true
			}
		}
		if !more {
			return errors.New("MCP server denied access with the current OAuth scopes")
		}
	} else if current != nil {
		// Another request can have a new token already.
		token, err := current.Token()
		if err == nil && !strings.HasSuffix(request.Header.Get("Authorization"), " "+token.AccessToken) {
			return nil
		}
	}
	if err := g.proofs.want(response); err != nil {
		return err
	}
	source, err := g.begin(ctx, params)
	if err == nil {
		_, err = source.Token()
	}
	if err != nil {
		if rejected, ok := errors.AsType[*oauth2.RetrieveError](err); ok {
			// Never publish the reply: it can hold credentials.
			err = refusedGrant(rejected)
			g.mu.Lock()
			g.failed = err
			g.mu.Unlock()
		}
		return err
	}
	g.mu.Lock()
	g.source = source
	g.mu.Unlock()
	return nil
}

func refusedGrant(rejected *oauth2.RetrieveError) error {
	reason := ""
	switch rejected.ErrorCode {
	case "invalid_client", "unauthorized_client":
		reason = "Check the client ID and the client secret in MCP settings."
	case "invalid_grant":
		reason = "Check the identity token in MCP settings: it can be too old, or for another server."
	case "invalid_scope":
		reason = "Check the permissions in MCP settings."
	case "unsupported_grant_type":
		reason = "Choose another way to sign in, in MCP settings."
	default:
		reason = "Check the sign-in settings of this server, then try again."
	}
	return errors.New("the authorization server refused this access. " + reason)
}

// begin finds the token server of the configured issuer and returns the source
// of access tokens.
func (g *grantAccess) begin(ctx context.Context, params map[string]string) (oauth2.TokenSource, error) {
	resource, err := g.resource(ctx, params["resource_metadata"])
	if err != nil {
		return nil, err
	}
	issued := func(server string) bool {
		return strings.TrimSuffix(server, "/") == strings.TrimSuffix(g.config.OAuthIssuer, "/")
	}
	if !slices.ContainsFunc(resource.AuthorizationServers, issued) {
		return nil, errors.New("the MCP server does not use the issuer in its settings; check the issuer address")
	}
	metadata, err := signInServer(ctx, g.config.OAuthIssuer, g.client)
	if err != nil {
		return nil, errors.New("could not check the OAuth issuer; check its URL in MCP settings")
	}
	if !trustedTokenEndpoint(g.config, metadata.TokenEndpoint) {
		return nil, errors.New("OAuth token endpoint must belong to the configured issuer, not the MCP resource")
	}
	if len(g.scopes) == 0 {
		g.scopes = slices.Clone(g.config.OAuthScopes)
	}
	if len(g.scopes) == 0 {
		g.scopes = challengedScopes(params["scope"])
	}
	if len(g.scopes) == 0 {
		g.scopes = slices.Clone(resource.ScopesSupported)
	}
	// The source lives as long as the connection, not as this request.
	lifetime := context.WithValue(g.lifetime, oauth2.HTTPClient, g.client)
	return oauth2.ReuseTokenSource(nil, grantSource(func() (*oauth2.Token, error) {
		token, err := g.token(lifetime, metadata, resource.Resource)
		if err != nil {
			return nil, err
		}
		g.proofs.bind(token)
		g.remember(token)
		return token, nil
	})), nil
}

type grantSource func() (*oauth2.Token, error)

func (s grantSource) Token() (*oauth2.Token, error) { return s() }

// resource reads who protects the server (RFC 9728).
func (g *grantAccess) resource(ctx context.Context, hint string) (*oauthex.ProtectedResourceMetadata, error) {
	endpoint, err := url.Parse(g.config.URL)
	if err != nil {
		return nil, err
	}
	root := *endpoint
	root.Path, root.RawPath, root.RawQuery = "", "", ""
	const known = "/.well-known/oauth-protected-resource"
	places := [][2]string{{root.String() + known + strings.TrimSuffix(endpoint.EscapedPath(), "/"), g.config.URL}, {root.String() + known, root.String()}}
	if hint != "" {
		places = slices.Insert(places, 0, [2]string{hint, g.config.URL})
	}
	for _, place := range places {
		if found, err := oauthex.GetProtectedResourceMetadata(ctx, place[0], place[1], g.client); err == nil && found != nil {
			return found, nil
		}
	}
	return nil, errors.New("the MCP server does not say how to sign in; check its address")
}

// token asks for one access token.
func (g *grantAccess) token(ctx context.Context, server *oauthex.AuthServerMeta, resource string) (*oauth2.Token, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	request := &clientcredentials.Config{ClientID: g.config.OAuthClientID, TokenURL: server.TokenEndpoint, Scopes: g.scopes,
		EndpointParams: url.Values{"resource": {resource}}}
	secret, err := g.manager.optionalSecret(g.config.CredentialRef)
	if err != nil {
		return nil, err
	}
	if err := authenticateClient(request, secret, server); err != nil {
		return nil, err
	}
	if g.identity == nil {
		return request.Token(ctx)
	}
	identity, err := g.identity(ctx)
	if err != nil {
		return nil, err
	}
	g.remember(&oauth2.Token{AccessToken: identity})
	if g.config.Auth == captypes.AuthCompany {
		if identity, err = g.exchangeIdentity(ctx, identity, server.Issuer, resource); err != nil {
			return nil, err
		}
	}
	request.EndpointParams.Set("grant_type", grantJWTBearer)
	request.EndpointParams.Set("assertion", identity)
	return request.Token(ctx)
}

// authenticateClient adds the client's secret or, when the secret is a private
// key, a short statement that the key signs.
func authenticateClient(request *clientcredentials.Config, secret string, server *oauthex.AuthServerMeta) error {
	request.AuthStyle = oauth2.AuthStyleInParams
	if secret == "" {
		return nil
	}
	if private, ok := strings.CutPrefix(strings.TrimSpace(secret), "-----BEGIN "); ok {
		method, key, err := signingKey(private)
		if err != nil {
			return err
		}
		now := time.Now()
		statement, err := jwt.NewWithClaims(method, jwt.MapClaims{
			"iss": request.ClientID, "sub": request.ClientID, "aud": server.Issuer, "jti": rand.Text(),
			"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		}).SignedString(key)
		if err != nil {
			return errors.New("could not sign with the private key of this server")
		}
		request.EndpointParams.Set("client_assertion_type", assertionJWTBearer)
		request.EndpointParams.Set("client_assertion", statement)
		return nil
	}
	request.ClientSecret = secret
	// A server that names no method takes the secret in the header (RFC 8414).
	if methods := server.TokenEndpointAuthMethodsSupported; len(methods) == 0 || slices.Contains(methods, "client_secret_basic") {
		request.AuthStyle = oauth2.AuthStyleInHeader
	}
	return nil
}

// signingKey reads a PEM key from after its first mark. A one-line field or an
// environment variable can lose the line breaks of the key or show them as \n,
// so the breaks do not count.
func signingKey(private string) (jwt.SigningMethod, crypto.PrivateKey, error) {
	_, body, _ := strings.Cut(private, "-----")
	body, _, _ = strings.Cut(body, "-----END ")
	data, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(strings.ReplaceAll(body, `\n`, " ")), ""))
	var key any
	if err == nil {
		if key, err = x509.ParsePKCS8PrivateKey(data); err != nil {
			if key, err = x509.ParseECPrivateKey(data); err != nil {
				key, err = x509.ParsePKCS1PrivateKey(data)
			}
		}
	}
	if err != nil {
		return nil, nil, errors.New("the private key of this server is not readable; use a PEM key without a password")
	}
	switch key := key.(type) {
	case *ecdsa.PrivateKey:
		switch key.Curve {
		case elliptic.P256():
			return jwt.SigningMethodES256, key, nil
		case elliptic.P384():
			return jwt.SigningMethodES384, key, nil
		case elliptic.P521():
			return jwt.SigningMethodES512, key, nil
		}
	case *rsa.PrivateKey:
		return jwt.SigningMethodRS256, key, nil
	case ed25519.PrivateKey:
		return jwt.SigningMethodEdDSA, key, nil
	}
	return nil, nil, errors.New("the private key of this server has an unknown type; use an EC, RSA or Ed25519 key")
}

// exchangeIdentity gives the company's sign-in server the person's identity
// token and gets the permission to use one MCP server with it.
func (g *grantAccess) exchangeIdentity(ctx context.Context, identity, issuer, resource string) (string, error) {
	metadata, err := signInServer(ctx, g.config.IdentityIssuer, g.client)
	if err != nil {
		return "", errors.New("could not reach the company sign-in; check its address in MCP settings")
	}
	client := &oauthex.ClientCredentials{ClientID: g.config.IdentityClientID}
	secret, err := g.manager.optionalSecret(g.config.IdentitySecret)
	if err != nil {
		return "", err
	}
	if secret != "" {
		client.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: secret}
	}
	permission, err := oauthex.ExchangeToken(ctx, metadata.TokenEndpoint, &oauthex.TokenExchangeRequest{
		RequestedTokenType: oauthex.TokenTypeIDJAG, Audience: issuer, Resource: resource, Scope: g.scopes,
		SubjectToken: identity, SubjectTokenType: oauthex.TokenTypeIDToken,
	}, client, g.client)
	if rejected, ok := errors.AsType[*oauth2.RetrieveError](err); ok {
		return "", rejected
	}
	if err != nil {
		return "", errors.New("the company sign-in did not answer as expected; try again")
	}
	g.remember(permission)
	return permission.AccessToken, nil
}

// signInServer reads the addresses of a sign-in server (RFC 8414, or OpenID
// Connect Discovery). The MCP library also refuses a server that does not name
// PKCE, which only sign-in in the browser needs and many company servers leave
// out.
func signInServer(ctx context.Context, issuer string, client *http.Client) (*oauthex.AuthServerMeta, error) {
	base, err := url.Parse(issuer)
	if err != nil || !oauthURL(base) {
		return nil, errors.New("invalid sign-in server address")
	}
	path := strings.Trim(base.Path, "/")
	places := []string{"/.well-known/oauth-authorization-server/" + path, "/.well-known/openid-configuration/" + path}
	if path != "" {
		places = append(places, "/"+path+"/.well-known/openid-configuration")
	}
	failure := errors.New("the sign-in server does not describe itself")
	for _, place := range places {
		page := url.URL{Scheme: base.Scheme, Host: base.Host, Path: strings.TrimSuffix(place, "/")}
		found, err := readSignInServer(ctx, page.String(), client)
		if err != nil {
			failure = err
			continue
		}
		if strings.TrimSuffix(found.Issuer, "/") != strings.TrimSuffix(issuer, "/") {
			return nil, errors.New("the sign-in server has another issuer address")
		}
		if token, err := url.Parse(found.TokenEndpoint); err != nil || !oauthURL(token) {
			return nil, errors.New("the sign-in server has no safe token address")
		}
		if page, err := url.Parse(found.AuthorizationEndpoint); found.AuthorizationEndpoint != "" && (err != nil || !oauthURL(page)) {
			return nil, errors.New("the sign-in server has no safe sign-in page")
		}
		return found, nil
	}
	return nil, failure
}

func readSignInServer(ctx context.Context, address string, client *http.Client) (*oauthex.AuthServerMeta, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the sign-in server answered with HTTP %d", response.StatusCode)
	}
	found := &oauthex.AuthServerMeta{}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(found); err != nil {
		return nil, errors.New("the sign-in server sent no valid description")
	}
	return found, nil
}

func (manager *Manager) optionalSecret(reference string) (string, error) {
	if reference == "" {
		return "", nil
	}
	secret, err := manager.resolveSecret(reference)
	if err != nil {
		return "", errors.New("OAuth client secret is not set; check its reference in MCP settings")
	}
	return secret, nil
}

// identityToken reads the token that proves who asks. A platform replaces such
// a token often, so it is read again for each use.
func (manager *Manager) identityToken(reference string) (string, error) {
	path, file := strings.CutPrefix(reference, "file:")
	if !file {
		token, err := manager.resolveSecret(reference)
		if err != nil {
			return "", errors.New("the identity token is not set; check its reference in MCP settings")
		}
		return currentToken(token)
	}
	source, err := os.Open(path)
	if err != nil {
		return "", errors.New("could not read the identity token file; check its path in MCP settings")
	}
	defer func() { _ = source.Close() }()
	data, err := io.ReadAll(io.LimitReader(source, maxIdentityToken+1))
	if err != nil || len(data) > maxIdentityToken || strings.TrimSpace(string(data)) == "" {
		return "", errors.New("the identity token file has no token; check its path in MCP settings")
	}
	return currentToken(strings.TrimSpace(string(data)))
}

// currentToken refuses a token that already ended, with a reason that the
// sign-in server would not give.
func currentToken(token string) (string, error) {
	if ends := tokenEnd(token); !ends.IsZero() && time.Now().After(ends) {
		return "", fmt.Errorf("the identity token ended at %s; get a new one", ends.Local().Format("2006-01-02 15:04"))
	}
	return token, nil
}

// tokenEnd returns when a token ends, or the zero time when it does not say.
// The sign-in server checks the token; this only reads its date.
func tokenEnd(token string) time.Time {
	var claims jwt.RegisteredClaims
	if _, _, err := jwt.NewParser().ParseUnverified(token, &claims); err != nil || claims.ExpiresAt == nil {
		return time.Time{}
	}
	return claims.ExpiresAt.Time
}

func validateGrant(config captypes.ConnectionConfig) error {
	issuer, err := url.Parse(config.OAuthIssuer)
	if err != nil || !oauthURL(issuer) || issuer.ForceQuery || issuer.RawQuery != "" || config.OAuthClientID == "" {
		return errors.New("set a valid OAuth issuer URL and a registered OAuth client ID")
	}
	if config.OAuthMetadataURL != "" {
		return errors.New("a metadata URL works only with sign-in in the browser")
	}
	for _, reference := range []string{config.CredentialRef, config.IdentitySecret} {
		name, stored := strings.CutPrefix(reference, "secret:")
		if reference != "" && (!stored || !ValidSecretName(name)) {
			return errors.New("enter a client secret as secret:NAME")
		}
	}
	company := config.Auth == captypes.AuthCompany
	switch {
	case config.Auth == captypes.AuthService && config.CredentialRef == "":
		return errors.New("sign-in with a service key needs its client secret as secret:NAME")
	case config.Auth == captypes.AuthWorkload && config.IdentityToken == "":
		return errors.New("sign-in with a workload identity needs its token")
	case !company && (config.IdentityIssuer != "" || config.IdentityClientID != "" || config.IdentitySecret != ""):
		return errors.New("company sign-in settings need the company sign-in")
	case config.Auth == captypes.AuthService && config.IdentityToken != "":
		return errors.New("an identity token does not go with a service key")
	}
	if company {
		if home, err := url.Parse(config.IdentityIssuer); err != nil || !oauthURL(home) || home.RawQuery != "" || config.IdentityClientID == "" {
			return errors.New("set the address of the company sign-in and the client ID that it gave you")
		}
	}
	return validIdentityReference(config.IdentityToken)
}

func validIdentityReference(reference string) error {
	if reference == "" {
		return nil
	}
	kind, name, _ := strings.Cut(reference, ":")
	switch {
	case kind == "secret" && ValidSecretName(name), kind == "env" && name != "", kind == "file" && filepath.IsAbs(name):
		return nil
	}
	return errors.New("enter an identity token as secret:NAME, env:NAME or file: with a full path")
}
