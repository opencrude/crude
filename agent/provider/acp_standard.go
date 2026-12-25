package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"crude/types/usertext"
)

// AgentProtocolID is the wire protocol of an account whose model is an agent
// program that Crude starts on this computer and drives with the Agent Client
// Protocol (ACP). The agent owns its own model calls and login, so the HTTP
// parts of this package (requests, model listing, pricing) do not apply.
const AgentProtocolID = "acp"

// AgentAddressScheme starts the address of an agent account.
const AgentAddressScheme = "acp"

// ErrExternalAgent tells a caller that an operation needs an HTTP model API
// and this account is an ACP agent program or an MCP client. Side features
// (titles, decisions, native web search) skip such an account.
var ErrExternalAgent = errors.New("this account is an agent program or an MCP client, which has no HTTP model API")

// ACPStandard registers the Agent Client Protocol as a wire protocol, so an
// agent account uses the same account, model and session settings as a model
// API account. The turn loop gives its turns to an external runner; nothing
// encodes HTTP requests for it.
type ACPStandard struct{}

// Info names the protocol in the account settings.
func (s *ACPStandard) Info() ProtocolInfo {
	return ProtocolInfo{
		ID:          AgentProtocolID,
		Name:        "Agent Client Protocol",
		Description: "An agent program that Crude starts on this computer and controls with ACP, for example Claude Code, Codex, Gemini CLI or OpenCode.",
		Streaming:   FramingNDJSON,
	}
}

// EncodeRequest refuses: an agent program receives its turns over ACP, not HTTP.
func (s *ACPStandard) EncodeRequest(*ChatRequest) ([]byte, error) { return nil, ErrExternalAgent }

// DecodeResponse refuses for the same reason as EncodeRequest.
func (s *ACPStandard) DecodeResponse([]byte) (*ChatResponse, error) { return nil, ErrExternalAgent }

// NewStreamDecoder returns a decoder that refuses every event.
func (s *ACPStandard) NewStreamDecoder() StreamDecoder { return externalAgentDecoder{} }

type externalAgentDecoder struct{}

func (externalAgentDecoder) Decode(StreamEvent) (StreamUpdate, error) {
	return StreamUpdate{}, ErrExternalAgent
}

// AgentAddress identifies the agent program of an ACP account. Registry names
// an entry of the agent registry (for example "claude-acp"); otherwise
// Command is the program to start with Args and Env.
type AgentAddress struct {
	Registry string
	Command  string
	Args     []string
	Env      map[string]string
	// Account is the ID of the Crude account that gives the agent its
	// models. Empty means that the agent uses its own sign-in.
	Account string
	// CleanRoom is set for a clean room: Crude itself, started in an
	// isolated virtual machine and driven over ACP.
	CleanRoom *CleanRoomAddress
}

// CleanRoomAgent is the agent name of a clean room address.
const CleanRoomAgent = "cleanroom"

// Network policies of a clean room. Off allows no network at all; model
// requests reach the host through Crude's model relay, never the network.
// Registries allows the package registries in the clean room data, and open
// allows every public address.
const (
	CleanRoomNetworkOff        = "off"
	CleanRoomNetworkRegistries = "registries"
	CleanRoomNetworkOpen       = "open"
)

// CleanRoomAddress describes a clean room: which saved model accounts the
// agents in it may use through the host's model relay, and its network.
type CleanRoomAddress struct {
	// Accounts are the saved model accounts that the clean room may use. The
	// first is the account of the main agent. Credentials never enter the
	// clean room; the host adds them to each relayed request.
	Accounts []string
	// Network is one of the CleanRoomNetwork values; empty means off.
	Network string
	// Allow names more hosts that the clean room may reach.
	Allow []string
}

// NetworkPolicy returns the clean room's network policy, off when unset.
func (c CleanRoomAddress) NetworkPolicy() string {
	if c.Network == "" {
		return CleanRoomNetworkOff
	}
	return c.Network
}

// CleanRoomAccountAddress returns the address of a clean room whose main
// agent uses accountID, with the given network policy.
func CleanRoomAccountAddress(accountID, network string) string {
	return AgentAddress{CleanRoom: &CleanRoomAddress{Accounts: []string{accountID}, Network: network}}.String()
}

// ParseAgentAddress reads an agent account address. Three forms exist:
//
//	acp:<registry-id>                         an agent from the ACP registry
//	acp:command?path=<program>&arg=<a>&env=K=V  any program that speaks ACP
//	acp:cleanroom?account=<id>&net=<policy>&allow=<host>  Crude in a clean room
//
// The second form keeps the argument order of repeated arg values. Both forms
// take account=<account ID>: the agent then uses the models of that account.
// An env value can hold them as {{.Key}}, {{.Model}}, {{.Root}} and {{.V1}}.
func ParseAgentAddress(raw string) (AgentAddress, error) {
	raw = strings.TrimSpace(raw)
	scheme, rest, ok := strings.Cut(raw, ":")
	if !ok || !strings.EqualFold(scheme, AgentAddressScheme) {
		return AgentAddress{}, usertext.InputError("Enter an agent address that starts with acp:.")
	}
	name, query, _ := strings.Cut(rest, "?")
	if name == "" {
		return AgentAddress{}, usertext.InputError("Enter the agent name after acp:, for example acp:claude-acp.")
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		return AgentAddress{}, usertext.InputError("The part of the agent address after ? is not valid.")
	}
	if name == CleanRoomAgent {
		return parseCleanRoomAddress(values)
	}
	account := strings.TrimSpace(values.Get("account"))
	if name != "command" {
		if !validTemplateID(name) {
			return AgentAddress{}, usertext.InputError("Use only lowercase letters, digits, - and _ in the agent name.")
		}
		for key := range values {
			if key != "account" {
				return AgentAddress{}, usertext.InputError(fmt.Sprintf("Remove %s from the agent address. A registry agent takes only account.", key))
			}
		}
		return AgentAddress{Registry: name, Account: account}, nil
	}
	address := AgentAddress{Command: strings.TrimSpace(values.Get("path")), Args: values["arg"], Account: account}
	if address.Command == "" {
		return AgentAddress{}, usertext.InputError("Add path=<program> to the agent address.")
	}
	if strings.ContainsAny(address.Command, "/\\") && !filepath.IsAbs(address.Command) {
		return AgentAddress{}, usertext.InputError("Use the full path of the agent program, or only its name.")
	}
	for _, pair := range values["env"] {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || key == "" || strings.ContainsAny(key, "\x00=") {
			return AgentAddress{}, usertext.InputError("Write each env value as NAME=value.")
		}
		if address.Env == nil {
			address.Env = make(map[string]string)
		}
		address.Env[key] = value
	}
	for key := range values {
		switch key {
		case "path", "arg", "env", "account":
		default:
			return AgentAddress{}, usertext.InputError(fmt.Sprintf("Remove %s from the agent address. Use path, arg, env or account.", key))
		}
	}
	return address, nil
}

func parseCleanRoomAddress(values url.Values) (AgentAddress, error) {
	room := CleanRoomAddress{Network: strings.TrimSpace(values.Get("net"))}
	for key := range values {
		switch key {
		case "account", "net", "allow":
		default:
			return AgentAddress{}, usertext.InputError(fmt.Sprintf("Remove %s from the clean room address. Use account, net or allow.", key))
		}
	}
	for _, id := range values["account"] {
		id = strings.TrimSpace(id)
		if id == "" || slices.Contains(room.Accounts, id) {
			continue
		}
		room.Accounts = append(room.Accounts, id)
	}
	if len(room.Accounts) == 0 {
		return AgentAddress{}, usertext.InputError("Add account=<account> to the clean room address.")
	}
	switch room.Network {
	case "", CleanRoomNetworkOff, CleanRoomNetworkRegistries, CleanRoomNetworkOpen:
	default:
		return AgentAddress{}, usertext.InputError("Set net to off, registries or open in the clean room address.")
	}
	if room.Network == CleanRoomNetworkOff {
		room.Network = ""
	}
	for _, host := range values["allow"] {
		host = strings.ToLower(strings.TrimSpace(host))
		if host == "" || slices.Contains(room.Allow, host) {
			continue
		}
		if !validNetworkHost(host) {
			return AgentAddress{}, usertext.InputError(fmt.Sprintf("%s is not a host name. Write allow values as names such as example.com or *.example.com.", host))
		}
		room.Allow = append(room.Allow, host)
	}
	return AgentAddress{CleanRoom: &room}, nil
}

// validNetworkHost accepts a DNS name, optionally with a leading "*." for
// every name below it.
func validNetworkHost(host string) bool {
	name := strings.TrimPrefix(host, "*.")
	if len(name) > 253 || !strings.Contains(name, ".") {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}

// String writes the address in the form that ParseAgentAddress reads.
func (a AgentAddress) String() string {
	if room := a.CleanRoom; room != nil {
		values := url.Values{"account": append([]string(nil), room.Accounts...)}
		if room.Network != "" && room.Network != CleanRoomNetworkOff {
			values.Set("net", room.Network)
		}
		if len(room.Allow) > 0 {
			values["allow"] = append([]string(nil), room.Allow...)
		}
		return AgentAddressScheme + ":" + CleanRoomAgent + "?" + values.Encode()
	}
	if a.Registry != "" {
		if a.Account == "" {
			return AgentAddressScheme + ":" + a.Registry
		}
		return AgentAddressScheme + ":" + a.Registry + "?" + url.Values{"account": {a.Account}}.Encode()
	}
	values := url.Values{"path": {a.Command}}
	if a.Account != "" {
		values.Set("account", a.Account)
	}
	if len(a.Args) > 0 {
		values["arg"] = append([]string(nil), a.Args...)
	}
	// Sorted, so one address always gives the same text: sessions and
	// running agents are keyed by it.
	for _, key := range slices.Sorted(maps.Keys(a.Env)) {
		values.Add("env", key+"="+a.Env[key])
	}
	return AgentAddressScheme + ":command?" + values.Encode()
}

// ID is the durable identity of the agent program: the name that saved
// links between Crude sessions and agent sessions use. Unlike String it holds
// no argument or env value, which can hold a credential: a command address
// gives the program's name and a digest of its path, arguments and env names.
// Two addresses that start the same program with the same arguments have the
// same ID, so a changed credential or model account keeps the agent's sessions.
func (a AgentAddress) ID() string {
	if a.Registry != "" {
		return AgentAddressScheme + ":" + a.Registry
	}
	digest := sha256.New()
	if room := a.CleanRoom; room != nil {
		// A clean room is the same agent for its accounts, whatever its
		// network policy: changing the network keeps the agent's sessions.
		for _, id := range room.Accounts {
			_, _ = fmt.Fprintf(digest, "%d:%s;", len(id), id)
		}
		return AgentAddressScheme + ":" + CleanRoomAgent + ":" + hex.EncodeToString(digest.Sum(nil)[:12])
	}
	write := func(part string) {
		_, _ = fmt.Fprintf(digest, "%d:%s;", len(part), part)
	}
	write(a.Command)
	for _, arg := range a.Args {
		write("arg=" + arg)
	}
	for _, key := range slices.Sorted(maps.Keys(a.Env)) {
		write("env=" + key)
	}
	name := strings.ToLower(strings.TrimSuffix(filepath.Base(strings.ReplaceAll(a.Command, "\\", "/")), filepath.Ext(a.Command)))
	if !validTemplateID(name) {
		name = "program"
	}
	return AgentAddressScheme + ":command:" + name + ":" + hex.EncodeToString(digest.Sum(nil)[:12])
}

// IsAgentAddress reports whether value is written as an agent address. It
// does not validate the address.
func IsAgentAddress(value string) bool {
	scheme, _, ok := strings.Cut(strings.TrimSpace(value), ":")
	return ok && strings.EqualFold(scheme, AgentAddressScheme)
}

// CleanRoomOf returns the clean room of an account connection, if the account
// is a clean room.
func CleanRoomOf(connection Template) (CleanRoomAddress, bool) {
	if !strings.EqualFold(connection.APIStandard, AgentProtocolID) {
		return CleanRoomAddress{}, false
	}
	address, err := ParseAgentAddress(connection.ProviderURL)
	if err != nil || address.CleanRoom == nil {
		return CleanRoomAddress{}, false
	}
	return *address.CleanRoom, true
}

// IsExternalAgent reports whether this provider is an ACP agent account.
func (p *Provider) IsExternalAgent() bool {
	return p != nil && p.StandardName == AgentProtocolID
}

// ToolModel is the model whose own tool forms Crude offers. An agent program
// and an app that drives Crude get the tools over MCP, which has no text
// grammars: they get the common form of each tool, whatever model they use.
func (p *Provider) ToolModel(model string) string {
	if p != nil && (p.StandardName == AgentProtocolID || p.StandardName == DrivenProtocolID) {
		return ""
	}
	return model
}

// AgentAddress returns the agent address of an ACP account.
func (p *Provider) AgentAddress() (AgentAddress, error) {
	if !p.IsExternalAgent() {
		return AgentAddress{}, ErrExternalAgent
	}
	return ParseAgentAddress(p.BaseURL)
}

// ExternalModelLister lists the models of an agent account. The package that
// runs ACP agents installs it; a nil lister reports ErrModelsUnsupported.
type ExternalModelLister func(ctx context.Context, p *Provider) ([]ModelInfo, error)

var externalModels struct {
	sync.RWMutex
	list ExternalModelLister
}

// SetExternalModelLister installs the model lister for ACP agent accounts.
func SetExternalModelLister(list ExternalModelLister) {
	externalModels.Lock()
	externalModels.list = list
	externalModels.Unlock()
}

// ListModels lists the models of the account: from the HTTP listing of a
// model API, or from the agent itself for an ACP account.
func (p *Provider) ListModels(ctx context.Context) ([]ModelInfo, error) {
	if p.IsDriven() {
		return listDrivenModels(ctx, p)
	}
	if p.IsExternalAgent() {
		externalModels.RLock()
		list := externalModels.list
		externalModels.RUnlock()
		if list == nil {
			return nil, ErrModelsUnsupported
		}
		return list(ctx, p)
	}
	client, err := p.Client()
	if err != nil {
		return nil, err
	}
	// The client serves this one listing. Its idle connections would
	// otherwise stay open after the caller is done.
	defer client.CloseIdleConnections()
	return client.ListModels(ctx)
}
