package catalog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// DiagnosticCommand describes a built-in read-only request for diagnostics
// from a server without document pull. The catalog supplies the command,
// argument templates and response field names; the transport owns correlation.
// This recipe is never exposed as a general-purpose command tool.
type DiagnosticCommand struct {
	Command      string            `json:"command"`
	Requests     []json.RawMessage `json:"requests"`
	Success      string            `json:"success"`
	Items        string            `json:"items"`
	Start        string            `json:"start"`
	End          string            `json:"end"`
	Line         string            `json:"line"`
	Character    string            `json:"character"`
	PositionBase int               `json:"position_base"`
	Message      string            `json:"message"`
	Code         string            `json:"code"`
	Category     string            `json:"category"`
	Severity     map[string]uint32 `json:"severity"`
	Source       string            `json:"source"`
}

// DocumentURIPlaceholder is replaced as one complete JSON string argument.
const DocumentURIPlaceholder = "${document_uri}"

var diagnosticField = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._]{0,63}$`)

func validateDiagnosticCommand(r *DiagnosticCommand) error {
	for _, field := range []string{r.Command, r.Success, r.Items, r.Start, r.End, r.Line, r.Character, r.Message, r.Code, r.Category, r.Source} {
		if !diagnosticField.MatchString(field) {
			return fmt.Errorf("%w: invalid diagnostic command field", errInvalidInput)
		}
	}
	if len(r.Requests) == 0 || len(r.Requests) > 4 || len(r.Severity) == 0 || len(r.Severity) > 8 || r.PositionBase < 0 || r.PositionBase > 1 {
		return fmt.Errorf("%w: invalid diagnostic command limits", errInvalidInput)
	}
	for _, request := range r.Requests {
		var arguments []json.RawMessage
		if len(request) > 8192 || json.Unmarshal(request, &arguments) != nil || len(arguments) == 0 || len(arguments) > 8 ||
			bytes.Count(request, []byte(`"`+DocumentURIPlaceholder+`"`)) != 1 || strings.Count(string(request), DocumentURIPlaceholder) != 1 {
			return fmt.Errorf("%w: invalid diagnostic command arguments", errInvalidInput)
		}
	}
	for category, severity := range r.Severity {
		if !diagnosticField.MatchString(category) || severity < 1 || severity > 4 {
			return fmt.Errorf("%w: invalid diagnostic command category", errInvalidInput)
		}
	}
	return nil
}

func cloneDiagnosticCommand(r *DiagnosticCommand) *DiagnosticCommand {
	if r == nil {
		return nil
	}
	copy := *r
	copy.Requests = slices.Clone(r.Requests)
	for i, request := range copy.Requests {
		copy.Requests[i] = bytes.Clone(request)
	}
	copy.Severity = make(map[string]uint32, len(r.Severity))
	for category, severity := range r.Severity {
		copy.Severity[category] = severity
	}
	return &copy
}
