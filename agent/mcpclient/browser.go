package mcpclient

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"golang.org/x/oauth2"

	captypes "crude/types/capability"
)

// browserFlow is one sign-in in the browser. Its page returns to a server on
// this computer, or the person enters the return address in Settings.
type browserFlow struct {
	manager  *Manager
	config   captypes.ConnectionConfig
	epoch    uint64
	flow     *authorizationFlow
	redirect string
	close    func()
}

func (manager *Manager) openBrowserFlow(ctx context.Context, config captypes.ConnectionConfig, lifetime context.Context, epoch uint64) (*browserFlow, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	redirect := "http://" + listener.Addr().String() + "/callback"
	flow := &authorizationFlow{callback: make(chan string, 1), redirect: redirect, epoch: epoch}
	manager.mu.Lock()
	if entry := manager.connections[config.ID]; manager.closed || entry == nil || entry.epoch != epoch || ctx.Err() != nil {
		manager.mu.Unlock()
		_ = listener.Close()
		return nil, context.Canceled
	}
	manager.authCallbacks[config.ID] = flow
	manager.mu.Unlock()
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second}
	cleanup := sync.OnceFunc(func() {
		// Receiving the code wakes the token exchange before this handler has
		// returned. Graceful bounded shutdown lets its HTTP acknowledgement
		// finish rather than racing server.Close against the browser response.
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			_ = server.Close()
		}
		manager.mu.Lock()
		if manager.authCallbacks[config.ID] == flow {
			delete(manager.authCallbacks, config.ID)
		}
		if entry := manager.connections[config.ID]; entry != nil && entry.epoch == epoch {
			entry.state.AuthPending, entry.state.AuthURL = false, ""
		}
		manager.mu.Unlock()
	})
	stop := context.AfterFunc(lifetime, cleanup)
	server.Handler = http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/callback" {
			http.NotFound(writer, request)
			return
		}
		if err := manager.submitAuthorization(config.ID, flow, redirect+"?"+request.URL.RawQuery); err != nil {
			http.Error(writer, "This sign-in link is no longer active.", http.StatusGone)
			return
		}
		_, _ = writer.Write([]byte("Authorization received. You may return to Crude."))
	})
	go func() { _ = server.Serve(listener) }()
	return &browserFlow{manager: manager, config: config, epoch: epoch, flow: flow, redirect: redirect, close: func() { stop(); cleanup() }}, nil
}

// wait shows the sign-in page and returns what it answered.
func (b *browserFlow) wait(ctx context.Context, page string) (*auth.AuthorizationResult, error) {
	defer b.close()
	manager := b.manager
	manager.mu.Lock()
	entry := manager.connections[b.config.ID]
	if manager.closed || entry == nil || entry.epoch != b.epoch || ctx.Err() != nil {
		manager.mu.Unlock()
		return nil, context.Canceled
	}
	entry.state.AuthPending, entry.state.AuthURL = true, page
	manager.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case returned := <-b.flow.callback:
		parsed, err := url.Parse(returned)
		if err != nil {
			return nil, errors.New("invalid authorization return URL")
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		query := parsed.Query()
		if query.Get("error") != "" || query.Get("code") == "" {
			return nil, errors.New("MCP authorization was declined")
		}
		return &auth.AuthorizationResult{Code: query.Get("code"), State: query.Get("state"), Iss: query.Get("iss")}, nil
	}
}

// signInAtCompany signs the person in at the company's server (OpenID Connect)
// and stores the result for later connections.
func (b *browserFlow) signInAtCompany(ctx context.Context, client *http.Client) error {
	defer b.close()
	config, manager := b.config, b.manager
	metadata, err := signInServer(ctx, config.IdentityIssuer, client)
	if err != nil {
		return errors.New("could not reach the company sign-in; check its address in MCP settings")
	}
	if metadata.AuthorizationEndpoint == "" {
		return errors.New("the company sign-in has no sign-in page; enter an identity token in MCP settings")
	}
	secret, err := manager.optionalSecret(config.IdentitySecret)
	if err != nil {
		return err
	}
	scopes := []string{"openid"}
	if slices.Contains(metadata.ScopesSupported, "offline_access") {
		scopes = append(scopes, "offline_access")
	}
	request := oauth2.Config{ClientID: config.IdentityClientID, ClientSecret: secret, RedirectURL: b.redirect, Scopes: scopes,
		Endpoint: oauth2.Endpoint{AuthURL: metadata.AuthorizationEndpoint, TokenURL: metadata.TokenEndpoint, AuthStyle: oauth2.AuthStyleInParams}}
	if secret != "" && !slices.Contains(metadata.TokenEndpointAuthMethodsSupported, "client_secret_post") {
		request.Endpoint.AuthStyle = oauth2.AuthStyleInHeader
	}
	state, nonce, verifier := rand.Text(), rand.Text(), oauth2.GenerateVerifier()
	answer, err := b.wait(ctx, request.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("nonce", nonce)))
	if err != nil {
		return err
	}
	if answer.State != state || answer.Iss != "" && answer.Iss != metadata.Issuer {
		return errors.New("the sign-in page answered for another sign-in; sign in again")
	}
	token, err := request.Exchange(context.WithValue(ctx, oauth2.HTTPClient, client), answer.Code, oauth2.VerifierOption(verifier))
	if err != nil {
		return errors.New("the company sign-in did not give access; sign in again")
	}
	identity, _ := token.Extra("id_token").(string)
	var claims struct {
		jwt.RegisteredClaims
		Nonce string `json:"nonce"`
	}
	// The token came straight from the company's server over TLS, so its
	// claims need no signature check (OpenID Connect Core, 3.1.3.7).
	if _, _, err := jwt.NewParser().ParseUnverified(identity, &claims); err != nil || claims.Issuer != metadata.Issuer || !slices.Contains(claims.Audience, config.IdentityClientID) || claims.Nonce != nonce {
		return errors.New("the company sign-in gave no valid identity; sign in again")
	}
	saved := credential{ID: config.ID, Endpoint: config.URL, Binding: oauthBinding(config), Config: request, Token: *token, IdentityToken: identity}
	saved.Config.ClientSecret = ""
	return manager.persistToken(ctx, b.epoch, saved)
}

// companyIdentity returns the identity of the person from an earlier sign-in.
// It gets a new one from the company's server without the person if it can.
func (manager *Manager) companyIdentity(lifetime context.Context, epoch uint64, config captypes.ConnectionConfig, client *http.Client) (string, error) {
	saved, err := manager.loadCredential(config)
	if err != nil {
		return "", err
	}
	if saved == nil || saved.IdentityToken == "" {
		return "", errNeedsSignIn
	}
	if ends := tokenEnd(saved.IdentityToken); ends.IsZero() || time.Until(ends) > time.Minute {
		return saved.IdentityToken, nil
	}
	if saved.Token.RefreshToken == "" {
		return "", errNeedsSignIn
	}
	request := saved.Config
	if request.ClientSecret, err = manager.optionalSecret(config.IdentitySecret); err != nil {
		return "", err
	}
	saved.Token.Expiry = time.Now().Add(-time.Minute) // The identity ended, whatever the access token says.
	source := manager.newTokenSource(lifetime, epoch, *saved, request, client, &tokenProofs{})
	if _, err := source.Token(); err != nil {
		return "", err
	}
	if ends := tokenEnd(source.credential.IdentityToken); time.Until(ends) <= 0 {
		return "", errNeedsSignIn
	}
	return source.credential.IdentityToken, nil
}

// grantHandler signs in without the browser, or with one sign-in at the
// company's server first.
func (manager *Manager) grantHandler(ctx context.Context, config captypes.ConnectionConfig, lifetime context.Context, epoch uint64, interactive bool, proofs *tokenProofs) (auth.OAuthHandler, func(), error) {
	client := manager.oauthHTTPClient("", "", proofs)
	context.AfterFunc(lifetime, client.CloseIdleConnections)
	access := &grantAccess{manager: manager, config: config, lifetime: lifetime, client: client, proofs: proofs,
		remember: func(token *oauth2.Token) {
			manager.mu.Lock()
			defer manager.mu.Unlock()
			if entry := manager.connections[config.ID]; entry != nil && entry.epoch == epoch {
				entry.rememberToken(*token)
			}
		}}
	switch {
	case config.IdentityToken != "":
		access.identity = func(context.Context) (string, error) { return manager.identityToken(config.IdentityToken) }
	case config.Auth == captypes.AuthCompany:
		// The company's server gets no proof: it knows nothing of this key.
		company := manager.oauthHTTPClient("", "", &tokenProofs{})
		context.AfterFunc(lifetime, company.CloseIdleConnections)
		if interactive {
			browser, err := manager.openBrowserFlow(ctx, config, lifetime, epoch)
			if err != nil {
				return nil, func() {}, err
			}
			if err := browser.signInAtCompany(ctx, company); err != nil {
				return nil, func() {}, err
			}
		}
		access.identity = func(context.Context) (string, error) {
			return manager.companyIdentity(lifetime, epoch, config, company)
		}
	}
	return access, func() {}, nil
}
