package provider

import (
	"fmt"
	"net/http"

	"crude/internal/network"
)

// Route is how requests of this connection reach the network.
func (p *Provider) Route() *network.Route { return p.route }

// HTTPClient returns a client that uses this connection's dialer, proxy and
// trust settings, for services that the account offers beside its chat API
// (speech, transcription, realtime). Pair it with RequestHeaders, which
// resolves the bound account's credentials for each request. The client sets
// no overall timeout; callers bound each request with a context.
func (p *Provider) HTTPClient() (*http.Client, error) {
	if err := p.dial.Validate(); err != nil {
		return nil, fmt.Errorf("provider %s connection settings: %w", p.ID, err)
	}
	return newHTTPClient(p.route, p.dial.resolve())
}
