// Package mcptools offers Crude's own agent tools on an MCP server. An app
// that drives an agent of Crude (agent/mcphost) and an agent program that
// works for Crude (agent/harness) get the same tools in the same form.
package mcptools

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"crude/agent/provider"
)

// Publisher keeps the tools of an MCP server equal to the tools of an agent.
type Publisher struct {
	server *mcp.Server
	call   mcp.ToolHandler

	// setMu orders tool list changes; mu guards the field below.
	setMu sync.Mutex
	mu    sync.Mutex
	tools map[string]provider.ToolDef
}

// NewPublisher makes a publisher for server. call runs each tool.
func NewPublisher(server *mcp.Server, call mcp.ToolHandler) *Publisher {
	return &Publisher{server: server, call: call, tools: map[string]provider.ToolDef{}}
}

// Has reports whether the server offers a tool now.
func (p *Publisher) Has(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.tools[name]
	return ok
}

// Set offers defs and nothing else. The server tells its clients when the
// list changes. It returns the offered tools in the order of their names, and
// whether the list changed. A tool that MCP cannot express, such as one with a
// text grammar instead of a schema, is left out.
func (p *Publisher) Set(defs []provider.ToolDef) ([]provider.ToolDef, bool) {
	p.setMu.Lock()
	defer p.setMu.Unlock()
	next := map[string]provider.ToolDef{}
	schemas := map[string]map[string]any{}
	for _, def := range defs {
		name := def.Function.Name
		if def.Format != nil || !validName(name) {
			continue
		}
		schema := map[string]any{"type": "object"}
		if len(bytes.TrimSpace(def.Function.Parameters)) > 0 {
			if err := json.Unmarshal(def.Function.Parameters, &schema); err != nil || schema["type"] != "object" {
				continue
			}
		}
		next[name] = def
		schemas[name] = schema
	}
	same := func(a, b provider.ToolDef) bool {
		return a.Function.Description == b.Function.Description && bytes.Equal(a.Function.Parameters, b.Function.Parameters)
	}
	p.mu.Lock()
	var add, remove []string
	for name := range p.tools {
		if _, ok := next[name]; !ok {
			remove = append(remove, name)
		}
	}
	for name, def := range next {
		if old, ok := p.tools[name]; !ok || !same(def, old) {
			add = append(add, name)
		}
	}
	p.tools = next
	p.mu.Unlock()
	if len(remove) > 0 {
		p.server.RemoveTools(remove...)
	}
	slices.Sort(add)
	for _, name := range add {
		p.server.AddTool(&mcp.Tool{Name: name, Description: next[name].Function.Description, InputSchema: schemas[name]}, p.call)
	}
	offered := make([]provider.ToolDef, 0, len(next))
	for _, name := range slices.Sorted(maps.Keys(next)) {
		offered = append(offered, next[name])
	}
	return offered, len(add)+len(remove) > 0
}

// validName is the MCP tool name rule: 1 to 128 letters, digits, '_', '-'
// and '.'.
func validName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-' && r != '.' {
			return false
		}
	}
	return true
}

// Arguments returns the arguments of a tool call as a JSON object, or false
// when they are not one.
func Arguments(request *mcp.CallToolRequest) (string, bool) {
	raw := bytes.TrimSpace(request.Params.Arguments)
	if len(raw) == 0 || string(raw) == "null" {
		return "{}", true
	}
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil {
		return "", false
	}
	return string(raw), true
}

// Error is a tool result that reports a problem.
func Error(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: true}
}

// Content converts parts of a message or a tool result to MCP content. MCP
// clients take text and images; other files are named.
func Content(parts []provider.ContentPart) []mcp.Content {
	var out []mcp.Content
	for _, part := range parts {
		switch {
		case part.Type == "text":
			if part.Text != "" {
				out = append(out, &mcp.TextContent{Text: part.Text})
			}
		case len(part.Data) > 0 && strings.HasPrefix(part.MimeType, "image/"):
			out = append(out, &mcp.ImageContent{Data: part.Data, MIMEType: part.MimeType})
		case part.ImageURL != nil:
			if mime, data, ok := dataURL(part.ImageURL.URL); ok {
				out = append(out, &mcp.ImageContent{Data: data, MIMEType: mime})
			} else {
				out = append(out, &mcp.TextContent{Text: "Image: " + part.ImageURL.URL})
			}
		case part.Filename != "":
			out = append(out, &mcp.TextContent{Text: fmt.Sprintf("Attached file %s (%s) is not shown over MCP.", part.Filename, part.MimeType)})
		}
	}
	return out
}

func dataURL(raw string) (string, []byte, bool) {
	rest, ok := strings.CutPrefix(raw, "data:")
	if !ok {
		return "", nil, false
	}
	header, payload, ok := strings.Cut(rest, ",")
	mime, base64Mark := strings.CutSuffix(header, ";base64")
	if !ok || !base64Mark || !strings.HasPrefix(mime, "image/") {
		return "", nil, false
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", nil, false
	}
	return mime, data, true
}
