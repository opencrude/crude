package mcpclient

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

const (
	proofHeader   = "DPoP"
	nonceHeader   = "DPoP-Nonce"
	useNonce      = "use_dpop_nonce"
	maxTokenReply = 64 << 10
)

// tokenProofs proves that requests come from the holder of a token (DPoP, RFC 9449).
// A connection uses it only when its server asks for it: a sign-in server can
// offer such tokens to every client, and a server that knows only bearer tokens
// would then refuse them.
type tokenProofs struct {
	mu     sync.Mutex
	key    *ecdsa.PrivateKey
	nonces map[string]string   // the last nonce of each origin
	bound  map[string]struct{} // access tokens that need a proof
}

// want makes the key of the connection when the server's challenge asks for
// proofs.
func (p *tokenProofs) want(response *http.Response) error {
	asked := false
	for _, challenge := range challengesOf(response) {
		asked = asked || challenge.Scheme == "dpop"
	}
	if !asked {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.key != nil {
		return nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	p.key = key
	return nil
}

// restore takes the key that a stored token is bound to.
func (p *tokenProofs) restore(stored []byte) error {
	if len(stored) == 0 {
		return nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(stored)
	key, ok := parsed.(*ecdsa.PrivateKey)
	if err != nil || !ok || key.Curve != elliptic.P256() {
		return errors.New("MCP credential is invalid; sign in again")
	}
	p.mu.Lock()
	p.key = key
	p.mu.Unlock()
	return nil
}

// stored returns the key for the credential file, or nil when there is none.
func (p *tokenProofs) stored() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.key == nil {
		return nil, nil
	}
	return x509.MarshalPKCS8PrivateKey(p.key)
}

// bind remembers a token that the server bound to the key.
func (p *tokenProofs) bind(token *oauth2.Token) {
	if token == nil || !strings.EqualFold(token.TokenType, "DPoP") {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bound == nil {
		p.bound = make(map[string]struct{})
	}
	p.bound[token.AccessToken] = struct{}{}
}

func (p *tokenProofs) binds(token string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.bound[token]
	return ok && p.key != nil
}

func (p *tokenProofs) active() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.key != nil
}

// sign returns a new proof for one request. A proof for a server also names the
// token that goes with it.
func (p *tokenProofs) sign(method string, target *url.URL, token string) (string, error) {
	p.mu.Lock()
	key, nonce := p.key, p.nonces[origin(target)]
	p.mu.Unlock()
	public, err := key.PublicKey.Bytes()
	if err != nil {
		return "", err
	}
	plain := base64.RawURLEncoding
	page := *target
	page.RawQuery, page.ForceQuery, page.Fragment, page.RawFragment, page.User = "", false, "", "", nil
	claims := jwt.MapClaims{"jti": rand.Text(), "htm": method, "htu": page.String(), "iat": time.Now().Unix()}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	if token != "" {
		sum := sha256.Sum256([]byte(token))
		claims["ath"] = plain.EncodeToString(sum[:])
	}
	proof := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	proof.Header["typ"] = "dpop+jwt"
	// An uncompressed point is 4, then x and y with 32 bytes each.
	proof.Header["jwk"] = map[string]string{"kty": "EC", "crv": "P-256", "x": plain.EncodeToString(public[1:33]), "y": plain.EncodeToString(public[33:])}
	return proof.SignedString(key)
}

// learn keeps the nonce that a server wants in the next proof. It reports
// whether the response gave one.
func (p *tokenProofs) learn(target *url.URL, response *http.Response) bool {
	nonce := response.Header.Get(nonceHeader)
	if nonce == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.nonces == nil {
		p.nonces = make(map[string]string)
	}
	p.nonces[origin(target)] = nonce
	return true
}

func origin(target *url.URL) string { return target.Scheme + "://" + strings.ToLower(target.Host) }

// send sends a request with a proof. A server that wants its own nonce in the
// proof refuses the request before it does anything, so the request goes once
// more with that nonce.
func (p *tokenProofs) send(base http.RoundTripper, request *http.Request, token string, refused func(*http.Response) bool) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		signed := request.Clone(request.Context())
		if attempt > 0 && request.Body != nil && request.Body != http.NoBody {
			body, err := request.GetBody()
			if err != nil {
				return nil, err
			}
			signed.Body = body
		}
		proof, err := p.sign(request.Method, request.URL, token)
		if err != nil {
			if signed.Body != nil {
				_ = signed.Body.Close()
			}
			return nil, err
		}
		signed.Header.Set(proofHeader, proof)
		if token != "" {
			signed.Header.Set("Authorization", "DPoP "+token)
		}
		response, err := base.RoundTrip(signed)
		if err != nil {
			return nil, err
		}
		again := p.learn(request.URL, response) && attempt == 0 && refused(response) &&
			(request.Body == nil || request.Body == http.NoBody || request.GetBody != nil)
		if !again {
			return response, nil
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxTokenReply))
		_ = response.Body.Close()
	}
}

// proofTransport adds the proof to requests for the MCP server whose token
// needs one. The MCP library sends every token as a bearer token.
type proofTransport struct {
	base   http.RoundTripper
	proofs *tokenProofs
}

func (t proofTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	token, ok := strings.CutPrefix(request.Header.Get("Authorization"), "Bearer ")
	if !ok || !t.proofs.binds(token) {
		return t.base.RoundTrip(request)
	}
	return t.proofs.send(t.base, request, token, func(response *http.Response) bool {
		if response.StatusCode != http.StatusUnauthorized {
			return false
		}
		for _, challenge := range challengesOf(response) {
			if challenge.Scheme == "dpop" && challenge.Params["error"] == useNonce {
				return true
			}
		}
		return false
	})
}

func (t proofTransport) CloseIdleConnections() {
	if base, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		base.CloseIdleConnections()
	}
}

// refusedToken reports whether a token server refused a request only because
// its proof needs a nonce. The body stays readable.
func refusedToken(response *http.Response) bool {
	if response.StatusCode != http.StatusBadRequest && response.StatusCode != http.StatusUnauthorized {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxTokenReply))
	response.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(body), response.Body), response.Body}
	var refusal struct {
		Error string `json:"error"`
	}
	return err == nil && json.Unmarshal(body, &refusal) == nil && refusal.Error == useNonce
}

func challengesOf(response *http.Response) []oauthex.Challenge {
	challenges, err := oauthex.ParseWWWAuthenticate(response.Header.Values("WWW-Authenticate"))
	if err != nil {
		return nil
	}
	return challenges
}
