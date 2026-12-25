package control

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// pageArguments are the fields of a page (inspect.Request).
var pageArguments = []string{"view", "filter", "snapshot_id", "offset", "limit", "max_bytes"}

// ArrangeInput puts the arguments that an agent sent where the command reads
// them. A model often sends limit beside page instead of in it, or wraps the
// arguments in the name of their schema. What it means is certain, and a refusal
// only makes it send the same again. An argument that the command does not have
// is an error that names those it has.
func ArrangeInput(command string, raw json.RawMessage) (json.RawMessage, error) {
	d, known := Lookup(command)
	var schema struct {
		Properties           map[string]json.RawMessage `json:"properties"`
		AdditionalProperties any                        `json:"additionalProperties"`
	}
	var input map[string]json.RawMessage
	if !known || json.Unmarshal(d.Input.Document, &schema) != nil || json.Unmarshal(raw, &input) != nil {
		return raw, nil
	}
	arranged := false
	if inner, wrapped := input["document"]; wrapped && len(input) == 1 && schema.Properties["document"] == nil {
		var arguments map[string]json.RawMessage
		if json.Unmarshal(inner, &arguments) == nil && arguments != nil {
			input, arranged = arguments, true
		}
	}
	if schema.Properties["page"] != nil {
		var page map[string]json.RawMessage
		if json.Unmarshal(input["page"], &page) != nil || page == nil {
			page = make(map[string]json.RawMessage)
		}
		for _, name := range pageArguments {
			value, given := input[name]
			if !given || schema.Properties[name] != nil {
				continue
			}
			if _, twice := page[name]; !twice {
				page[name] = value
			}
			delete(input, name)
			arranged = true
			input["page"], _ = json.Marshal(page)
		}
	}
	if schema.AdditionalProperties == false {
		for _, name := range slices.Sorted(maps.Keys(input)) {
			if schema.Properties[name] != nil {
				continue
			}
			if len(schema.Properties) == 0 {
				return nil, fmt.Errorf("%s takes no arguments; it does not have %q", command, name)
			}
			return nil, fmt.Errorf("%s has no argument %q. It takes %s", command, name, strings.Join(slices.Sorted(maps.Keys(schema.Properties)), ", "))
		}
	}
	if !arranged {
		return raw, nil
	}
	return json.Marshal(input)
}
