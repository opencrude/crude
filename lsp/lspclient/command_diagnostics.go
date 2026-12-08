package lspclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"crude/insight/catalog"
	"crude/types/setting"

	"github.com/charmbracelet/x/powernap/pkg/lsp"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
)

const commandDiagnosticID = "\x00command-diagnostics"

var errCommandAdmission = errors.New("diagnostic request expired before admission")

// Automatic commands come only from the reviewed built-in catalog, not a
// workspace-supplied pack or an arbitrary executeCommand argument.
func diagnosticCommand(spec setting.LSPServerSpec) *catalog.DiagnosticCommand {
	builtin, err := catalog.Builtin()
	if err != nil {
		return nil
	}
	base, ok := builtin.Server(spec.ServerID)
	if !ok || filepath.Base(spec.Command) != filepath.Base(base.Command) {
		return nil
	}
	return base.DiagnosticCommand
}

// requestCommandDiagnostics returns one correlated report only after every
// category answered successfully. Missing or cancelled responses are not an
// empty report. One request group per launch bounds work on a push server.
func requestCommandDiagnostics(ctx context.Context, client *lsp.Client, recipe *catalog.DiagnosticCommand, slot chan struct{}, uri string) (diagnosticPart, error) {
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	case <-ctx.Done():
		return diagnosticPart{}, errCommandAdmission
	}
	if err := ctx.Err(); err != nil {
		return diagnosticPart{}, errCommandAdmission
	}
	encoded, err := json.Marshal(uri)
	if err != nil {
		return diagnosticPart{}, err
	}
	placeholder := []byte(`"` + catalog.DocumentURIPlaceholder + `"`)
	var all diagnosticPart
	for _, template := range recipe.Requests {
		if err := ctx.Err(); err != nil {
			return diagnosticPart{}, err
		}
		args := bytes.Replace(template, placeholder, encoded, 1)
		raw, err := client.ExecuteCommandCancelable(ctx, recipe.Command, args)
		if err != nil {
			return diagnosticPart{}, err
		}
		part, err := decodeCommandDiagnostics(raw, recipe)
		if err != nil {
			return diagnosticPart{}, err
		}
		if len(all.diags)+len(part.diags) > maxTransportDiagnostics {
			return diagnosticPart{}, errors.New("language server diagnostic report is too large")
		}
		all.diags = append(all.diags, part.diags...)
	}
	return all, nil
}

func decodeCommandDiagnostics(raw json.RawMessage, recipe *catalog.DiagnosticCommand) (diagnosticPart, error) {
	var reply map[string]json.RawMessage
	var items []json.RawMessage
	if json.Unmarshal(raw, &reply) != nil || string(bytes.TrimSpace(reply[recipe.Success])) != "true" ||
		json.Unmarshal(reply[recipe.Items], &items) != nil || items == nil || len(items) > maxTransportDiagnostics {
		return diagnosticPart{}, errors.New("the language server did not return a complete diagnostic report")
	}
	part := diagnosticPart{diags: make([]protocol.Diagnostic, 0, len(items))}
	for _, item := range items {
		var entry map[string]json.RawMessage
		var category, message string
		if json.Unmarshal(item, &entry) != nil || json.Unmarshal(entry[recipe.Category], &category) != nil ||
			json.Unmarshal(entry[recipe.Message], &message) != nil || message == "" {
			return diagnosticPart{}, errors.New("the language server returned an invalid diagnostic")
		}
		start, startOK := commandDiagnosticPosition(entry[recipe.Start], recipe)
		end, endOK := commandDiagnosticPosition(entry[recipe.End], recipe)
		severity, known := recipe.Severity[category]
		if !startOK || !endOK || !known || end.Line < start.Line || end.Line == start.Line && end.Character < start.Character {
			return diagnosticPart{}, errors.New("the language server returned an invalid diagnostic range or severity")
		}
		var code any
		if rawCode, ok := entry[recipe.Code]; ok {
			if err := json.Unmarshal(rawCode, &code); err != nil {
				return diagnosticPart{}, fmt.Errorf("decode diagnostic code: %w", err)
			}
			switch code.(type) {
			case nil, string, float64:
			default:
				return diagnosticPart{}, errors.New("the language server returned an invalid diagnostic code")
			}
		}
		part.diags = append(part.diags, protocol.Diagnostic{Range: protocol.Range{Start: start, End: end},
			Severity: protocol.DiagnosticSeverity(severity), Message: message, Source: recipe.Source, Code: code})
	}
	return part, nil
}

func commandDiagnosticPosition(raw json.RawMessage, recipe *catalog.DiagnosticCommand) (protocol.Position, bool) {
	var fields map[string]json.RawMessage
	var line, col *uint32
	if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(fields[recipe.Line], &line) != nil ||
		json.Unmarshal(fields[recipe.Character], &col) != nil || line == nil || col == nil {
		return protocol.Position{}, false
	}
	base := uint32(recipe.PositionBase)
	if *line < base || *col < base {
		return protocol.Position{}, false
	}
	return protocol.Position{Line: *line - base, Character: *col - base}, true
}
