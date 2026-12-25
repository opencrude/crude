package mcptools

import (
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// sessionlessVersion is the first MCP version in which each request stands
	// alone. Older versions open a session first.
	sessionlessVersion = "2026-07-28"
	versionHeader      = "Mcp-Protocol-Version"
	// maxRequestBody takes a tool call that writes a large file.
	maxRequestBody = 64 << 20
)

// NewHandler serves server over HTTP for clients of every MCP version. The SDK
// serves one address either with sessions or without; a client of the newest
// version that finds only the older ones can then go on without opening the
// session that they need. So each request goes to the handler of its version.
func NewHandler(server *mcp.Server, options mcp.StreamableHTTPOptions) http.Handler {
	get := func(*http.Request) *mcp.Server { return server }
	options.MaxRequestBodyBytes = maxRequestBody
	sessions := mcp.NewStreamableHTTPHandler(get, &options)
	alone := options
	alone.Stateless = true
	sessionless := mcp.NewStreamableHTTPHandler(get, &alone)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(versionHeader) >= sessionlessVersion {
			sessionless.ServeHTTP(w, r)
			return
		}
		sessions.ServeHTTP(w, r)
	})
}
