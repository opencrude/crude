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
	if schema.Properties["id"] != nil && input["id"] == nil {
		// One name ends with _id, such as execution_id, and the command has
		// only id: the agent used the name that a result gave to it.
		var names []string
		for name := range input {
			if strings.HasSuffix(name, "_id") && schema.Properties[name] == nil {
				names = append(names, name)
			}
		}
		if len(names) == 1 {
			input["id"], arranged = input[names[0]], true
			delete(input, names[0])
		}
	}
	if schema.Properties["page"] != nil {
		var page map[string]json.RawMessage
		if json.Unmarshal(input["page"], &page) != nil || page == nil {
			page = make(map[string]json.RawMessage)
		}
		for name, value := range page {
			if slices.Contains(pageArguments, name) || schema.Properties[name] == nil {
				continue
			}
			if input[name] == nil {
				input[name] = value
			}
			delete(page, name)
			arranged = true
			input["page"], _ = json.Marshal(page)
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

// NameResource completes a resource that an agent named only once: in the
// arguments, or as the target of the command. It returns both.
func NameResource(command string, raw json.RawMessage, target string) (json.RawMessage, string) {
	d, _ := Lookup(command)
	name := d.resourceArgument()
	var input map[string]json.RawMessage
	if !d.Requires.Resource || name == "" || json.Unmarshal(raw, &input) != nil {
		return raw, target
	}
	var given string
	_ = json.Unmarshal(input[name], &given)
	switch {
	case target == "":
		target = given
	case input[name] == nil:
		if input == nil {
			input = make(map[string]json.RawMessage)
		}
		input[name], _ = json.Marshal(target)
		raw, _ = json.Marshal(input)
	}
	return raw, target
}

// resourceArgument is the argument that names the resource of the command.
func (d Descriptor) resourceArgument() string {
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(d.Input.Document, &schema)
	for _, name := range []string{"id", "operation_id"} {
		if schema.Properties[name] != nil {
			return name
		}
	}
	return ""
}

// NeedsTarget reports a command whose resource only the target can name.
func (d Descriptor) NeedsTarget() bool { return d.Requires.Resource && d.resourceArgument() == "" }
