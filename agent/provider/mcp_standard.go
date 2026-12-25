package provider

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"crude/types/usertext"
)

// DrivenProtocolID is the wire protocol of an account whose "model" is an
// outside program that connects to Crude's MCP server, for example Gemini or
// ChatGPT on the web. The outside model is the brain of a Crude agent: it
// calls the agent's own tools over the Model Context Protocol (MCP), and
// Crude runs them exactly as it runs the tool calls of a model API, with the
// same approvals, transcript and settings.
const DrivenProtocolID = "mcp"

// DrivenAddressScheme starts the address of an MCP client account.
const DrivenAddressScheme = "mcp"

// DrivenTemplateID is the account template of an MCP client.
const DrivenTemplateID = "mcp-client"

// DefaultDrivenListen is the default address of Crude's MCP server.
const DefaultDrivenListen = "127.0.0.1:7341"

// MCPStandard registers the Model Context Protocol server as a wire protocol,
// so that an MCP client account uses the same account, model and session
// settings as a model API account. The turn loop gives each step to the
// connected client; nothing encodes HTTP requests for it.
type MCPStandard struct{}

// Info names the protocol in the account settings.
func (s *MCPStandard) Info() ProtocolInfo {
	return ProtocolInfo{
		ID:          DrivenProtocolID,
		Name:        "MCP client",
		Description: "An app such as Gemini or ChatGPT on the web that connects to Crude's MCP server and drives a Crude agent with Crude's own tools.",
		Streaming:   FramingNDJSON,
	}
}

// EncodeRequest refuses: an MCP client receives its steps over MCP, not HTTP.
func (s *MCPStandard) EncodeRequest(*ChatRequest) ([]byte, error) { return nil, ErrExternalAgent }

// DecodeResponse refuses for the same reason as EncodeRequest.
func (s *MCPStandard) DecodeResponse([]byte) (*ChatResponse, error) { return nil, ErrExternalAgent }

// NewStreamDecoder returns a decoder that refuses every event.
func (s *MCPStandard) NewStreamDecoder() StreamDecoder { return externalAgentDecoder{} }

// DrivenAddress is where Crude's MCP server for an MCP client account
// listens, and the project folder of the sessions that the client starts.
type DrivenAddress struct {
	// Listen is the TCP host:port of the server.
	Listen string
	// PublicURL is the address that the client opens, for example a
	// Tailscale or reverse-proxy URL. Empty means the listen address.
	PublicURL string
	// Folder is the project folder of a new session. Empty means the home
	// folder.
	Folder string
}

// ParseDrivenAddress reads an MCP client account address:
//
//	mcp:serve?listen=127.0.0.1:7341&url=https://host.example&folder=/path
//
// Every value is optional.
func ParseDrivenAddress(raw string) (DrivenAddress, error) {
	raw = strings.TrimSpace(raw)
	scheme, rest, ok := strings.Cut(raw, ":")
	if !ok || !strings.EqualFold(scheme, DrivenAddressScheme) {
		return DrivenAddress{}, usertext.InputError("Enter an MCP server address that starts with mcp:.")
	}
	name, query, _ := strings.Cut(rest, "?")
	if name != "" && name != "serve" {
		return DrivenAddress{}, usertext.InputError("Write the MCP server address as mcp:serve?listen=host:port.")
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		return DrivenAddress{}, usertext.InputError("The part of the MCP server address after ? is not valid.")
	}
	for key := range values {
		switch key {
		case "listen", "url", "folder":
		default:
			return DrivenAddress{}, usertext.InputError("Remove " + key + " from the MCP server address. Use listen, url or folder.")
		}
	}
	address := DrivenAddress{
		Listen:    strings.TrimSpace(values.Get("listen")),
		PublicURL: strings.TrimSpace(values.Get("url")),
		Folder:    strings.TrimSpace(values.Get("folder")),
	}
	if address.Listen == "" {
		address.Listen = DefaultDrivenListen
	}
	if err := ValidateDrivenListen(address.Listen); err != nil {
		return DrivenAddress{}, err
	}
	if address.PublicURL != "" {
		parsed, err := url.Parse(address.PublicURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return DrivenAddress{}, usertext.InputError("Enter the public address as a full http:// or https:// address.")
		}
		address.PublicURL = strings.TrimRight(address.PublicURL, "/")
	}
	if address.Folder != "" && !filepath.IsAbs(address.Folder) {
		return DrivenAddress{}, usertext.InputError("Enter the full path of the project folder.")
	}
	return address, nil
}

// ValidateDrivenListen checks a listen host:port.
func ValidateDrivenListen(listen string) error {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return usertext.InputError("Enter the listen address as host:port, for example 127.0.0.1:7341.")
	}
	if host != "" && net.ParseIP(host) == nil && !validListenHost(host) {
		return usertext.InputError("Enter a valid host in the listen address.")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return usertext.InputError("Enter a port from 1 to 65535 in the listen address.")
	}
	return nil
}

func validListenHost(host string) bool {
	if len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}

// String writes the address in the form that ParseDrivenAddress reads.
func (a DrivenAddress) String() string {
	values := url.Values{}
	if a.Listen != "" {
		values.Set("listen", a.Listen)
	}
	if a.PublicURL != "" {
		values.Set("url", a.PublicURL)
	}
	if a.Folder != "" {
		values.Set("folder", a.Folder)
	}
	if len(values) == 0 {
		return DrivenAddressScheme + ":serve"
	}
	return DrivenAddressScheme + ":serve?" + values.Encode()
}

// Endpoint is the MCP address that a client opens for the access key. The
// key is part of the path, so that a client that cannot send a header can
// connect too.
func (a DrivenAddress) Endpoint(key string) string {
	base := a.PublicURL
	if base == "" {
		host, port, err := net.SplitHostPort(a.Listen)
		if err != nil {
			return ""
		}
		if host == "" || host == "0.0.0.0" || host == "::" {
			host = "127.0.0.1"
		}
		base = "http://" + net.JoinHostPort(host, port)
	}
	return base + "/mcp/" + url.PathEscape(key)
}

// NewDrivenKey makes a new access key for an MCP client account.
func NewDrivenKey() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// SetupError is a failure that only the person can fix, for example an
// account that cannot serve this agent. Recovery does not retry it.
type SetupError struct{ Message string }

func (e *SetupError) Error() string { return e.Message }

// IsDrivenAddress reports whether value is written as an MCP client account
// address. It does not validate the address.
func IsDrivenAddress(value string) bool {
	scheme, _, ok := strings.Cut(strings.TrimSpace(value), ":")
	return ok && strings.EqualFold(scheme, DrivenAddressScheme)
}

// IsDriven reports whether this provider is an MCP client account.
func (p *Provider) IsDriven() bool {
	return p != nil && p.StandardName == DrivenProtocolID
}

// HasModelAPI reports whether the account sends HTTP model requests. Agent
// programs and MCP clients do not.
func (p *Provider) HasModelAPI() bool {
	return p != nil && !p.IsExternalAgent() && !p.IsDriven()
}

// DrivenAddress returns the server address of an MCP client account.
func (p *Provider) DrivenAddress() (DrivenAddress, error) {
	if !p.IsDriven() {
		return DrivenAddress{}, ErrExternalAgent
	}
	return ParseDrivenAddress(p.BaseURL)
}

// DrivenModelLister lists the connected clients of an MCP client account.
// The package that serves MCP installs it.
type DrivenModelLister func(ctx context.Context, p *Provider) ([]ModelInfo, error)

var drivenModels struct {
	sync.RWMutex
	list DrivenModelLister
}

// SetDrivenModelLister installs the model lister for MCP client accounts.
func SetDrivenModelLister(list DrivenModelLister) {
	drivenModels.Lock()
	drivenModels.list = list
	drivenModels.Unlock()
}

func listDrivenModels(ctx context.Context, p *Provider) ([]ModelInfo, error) {
	drivenModels.RLock()
	list := drivenModels.list
	drivenModels.RUnlock()
	if list == nil {
		return nil, ErrModelsUnsupported
	}
	return list(ctx, p)
}
