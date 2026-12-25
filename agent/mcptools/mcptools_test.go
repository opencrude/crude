package mcptools

import (
	"encoding/json"
	"testing"

	"crude/agent/provider"
	"crude/agent/tools"
	captypes "crude/types/capability"
)

// An app asks the person less for a tool that only reads, so a tool that
// changes something must never say that it only reads.
func TestAnnotationsTellWhatAToolDoes(t *testing.T) {
	type hints struct{ reads, destroys, outside bool }
	for name, test := range map[string]struct {
		metadata tools.ToolMetadata
		known    bool
		want     hints
		title    string
	}{
		"read_file":           {tools.ToolMetadata{Effect: captypes.EffectRead}, true, hints{reads: true, destroys: true}, "Read file"},
		"write_file":          {tools.ToolMetadata{Effect: captypes.EffectWrite}, true, hints{destroys: true}, "Write file"},
		"delete_file":         {tools.ToolMetadata{Effect: captypes.EffectDelete}, true, hints{destroys: true}, "Delete file"},
		"execute_command":     {tools.ToolMetadata{Effect: captypes.EffectExecute}, true, hints{destroys: true}, "Execute command"},
		"agent_send":          {tools.ToolMetadata{Effect: captypes.EffectCommunication}, true, hints{}, "Agent send"},
		"capability_activate": {tools.ToolMetadata{Effect: captypes.EffectRead}, true, hints{destroys: true}, "Capability activate"},
		"mcp__files__find":    {tools.ToolMetadata{Effect: captypes.EffectWrite, Dynamic: true}, true, hints{destroys: true, outside: true}, "Files find"},
		"unknown":             {tools.ToolMetadata{}, false, hints{destroys: true}, "Unknown"},
	} {
		def := provider.ToolDef{}
		def.Function.Name = name
		tool := Tools([]provider.ToolDef{def}, func(string) (tools.ToolMetadata, bool) { return test.metadata, test.known })[0]
		raw, err := json.Marshal(tool)
		if err != nil {
			t.Fatal(err)
		}
		var kept Tool // the host keeps the list for the next start
		if err := json.Unmarshal(raw, &kept); err != nil {
			t.Fatal(err)
		}
		got := kept.annotations()
		// Without the hint, MCP reads a tool as destructive.
		seen := hints{reads: got.ReadOnlyHint, destroys: got.DestructiveHint == nil || *got.DestructiveHint, outside: got.OpenWorldHint != nil && *got.OpenWorldHint}
		if seen != test.want || got.Title != test.title {
			t.Errorf("%s: %+v %q, want %+v %q", name, seen, got.Title, test.want, test.title)
		}
	}
}
