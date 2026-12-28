// Package webmcp serves web_search and web_fetch over the built-in "web"
// connection. It runs in-process; the MCP client owns its lifetime.
package webmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"crude/agent/websearch"
	"crude/internal/network"
	captypes "crude/types/capability"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type tool struct {
	name        string
	description string
	schema      string
	run         func(context.Context, webClient, map[string]any) (string, error)
}

type webClient struct {
	*websearch.Client
	methods func() []websearch.Method
}

// defaultFetchPage is the paging granularity Crude uses for bounded reads
// (read_async_output pages the same way). A page is a reading unit, not a
// policy: the agent asks for more with limit or continues with offset.
const defaultFetchPage = 32768

var serverTools = []tool{
	{
		name: "web_search",
		description: "Search the web. Returns titles, URLs and snippets for pages matching the query. " +
			"Use for current information, documentation and general web content; read a result with web_fetch.",
		schema: `{"type":"object","properties":{` +
			`"query":{"type":"string","description":"What to search for"},` +
			`"max_results":{"type":"integer","description":"Results to return (1-10; default 6)"}` +
			`},"required":["query"]}`,
		run: func(ctx context.Context, client webClient, args map[string]any) (string, error) {
			var methods []websearch.Method
			if client.methods != nil {
				methods = client.methods()
			}
			return client.SearchWith(ctx, stringArg(args, "query"), boundedArg(args, "max_results", 6, 10), methods)
		},
	},
	{
		name: "web_fetch",
		description: "Fetch a URL and return its readable text. PDFs, Office documents and notebooks are converted to Markdown. " +
			"Use find to inspect a symbol or error without reading a whole file. Results are paged from cache.",
		schema: `{"type":"object","properties":{` +
			`"url":{"type":"string","description":"http(s) URL to read"},` +
			`"offset":{"type":"integer","description":"First character to return (1-based; default 1)"},` +
			`"find":{"type":"string","description":"Local literal search, any case, starting at offset. Return text around the match."},` +
			`"limit":{"type":"integer","description":"Characters to return (default 2048 with find, otherwise 32768)"}` +
			`},"required":["url"]}`,
		run: func(ctx context.Context, client webClient, args map[string]any) (string, error) {
			limit := intArg(args, "limit")
			find := stringArg(args, "find")
			if limit <= 0 {
				limit = defaultFetchPage
				if find != "" {
					limit = 2048
				}
			}
			return client.FetchAround(ctx, stringArg(args, "url"), find, intArg(args, "offset"), limit)
		},
	},
}

// New builds the server. lookup resolves the connection's optional provider
// settings (API keys and instance URLs).
// maxResultBytes is the client's bound on one encoded result; fetched pages
// are cut to fit it with a continuation offset.
func New(lookup func(string) string, maxResultBytes int) (*mcp.Server, map[string]captypes.Effect) {
	return NewWithSearchMethods(lookup, maxResultBytes, network.Application, nil)
}

// NewWithSearchMethods adds the server owner's account search methods. Each
// search snapshots them as it starts; tool arguments cannot reach or change
// them.
func NewWithSearchMethods(lookup func(string) string, maxResultBytes int, route *network.Route, methods func() []websearch.Method) (*mcp.Server, map[string]captypes.Effect) {
	client := webClient{Client: websearch.New(lookup), methods: methods}
	client.Route = route
	// Reserve the enclosing MCP and neutral result fields, not just the JSON
	// string. The ordinary MCP projection applies to built-ins too.
	client.SetResultBudget(max(1, maxResultBytes-4096))
	server := mcp.NewServer(&mcp.Implementation{Name: "crude-web", Version: "1"}, nil)
	effects := make(map[string]captypes.Effect, len(serverTools))
	for _, definition := range serverTools {
		var schema any
		if err := json.Unmarshal([]byte(definition.schema), &schema); err != nil {
			panic(fmt.Sprintf("webmcp: invalid %s schema: %v", definition.name, err))
		}
		run := definition.run
		server.AddTool(&mcp.Tool{
			Name: definition.name, Description: definition.description, InputSchema: schema,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(true)},
		}, func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := map[string]any{}
			if len(request.Params.Arguments) > 0 {
				if err := json.Unmarshal(request.Params.Arguments, &args); err != nil {
					return errorResult("arguments must be a JSON object: " + err.Error()), nil
				}
			}
			text, err := run(ctx, client, args)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if errors.Is(err, context.Canceled) {
					return nil, err
				}
				result := errorResult(err.Error())
				if _, failed := errors.AsType[*websearch.ProvidersFailed](err); failed {
					result.Meta = mcp.Meta{captypes.WebSearchOutage: true}
				}
				return result, nil
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
		})
		effects[definition.name] = captypes.EffectRead
	}
	return server, effects
}

// ToolNames lists the tools the server offers, in registration order.
func ToolNames() []string {
	names := make([]string, 0, len(serverTools))
	for _, definition := range serverTools {
		names = append(names, definition.name)
	}
	return names
}

func errorResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: true}
}

func stringArg(args map[string]any, name string) string {
	value, _ := args[name].(string)
	return value
}

func intArg(args map[string]any, name string) int {
	switch value := args[name].(type) {
	case float64:
		return int(value)
	case json.Number:
		n, _ := value.Int64()
		return int(n)
	case string:
		var n int
		_, _ = fmt.Sscan(value, &n)
		return n
	}
	return 0
}

func boundedArg(args map[string]any, name string, fallback, ceiling int) int {
	value := intArg(args, name)
	if value <= 0 {
		return fallback
	}
	return min(value, ceiling)
}
