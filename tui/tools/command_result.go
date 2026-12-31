package tools

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"

	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/types/command"
)

// CommandOutput never mistakes transport base64 for a command's text. Unknown
// encodings and binary bytes remain explicit, inspectable evidence.
func CommandOutput(result command.Result) string {
	output := result.Output
	if result.OutputEncoding != "" {
		if result.OutputEncoding != "base64" {
			return "Unsupported output encoding: " + result.OutputEncoding
		}
		raw, err := base64.StdEncoding.DecodeString(output)
		if err != nil {
			return "Command output could not be decoded: " + err.Error()
		}
		output = string(raw)
	}
	if !utf8.ValidString(output) || strings.ContainsRune(output, '\x00') {
		return fmt.Sprintf("Binary or non-UTF-8 output (%d bytes; hexadecimal):\n%s", len(output), hex.Dump([]byte(output)))
	}
	return output
}

// commandFacts is what the title of a command says about its result. The opened
// row has the rest.
func commandFacts(result command.Result) string {
	d, said := result.OutputDescriptor, []string(nil)
	if d.Status == command.Running {
		said = append(said, d.Handle)
		if d.Handle == "" && result.SessionID > 0 {
			said = append(said, fmt.Sprintf("session %d", result.SessionID))
		}
	}
	if result.ExitCode != nil && *result.ExitCode != 0 {
		said = append(said, fmt.Sprintf("exit %d", *result.ExitCode))
	}
	if page := result.Page; page != nil {
		said = append(said, fmt.Sprintf("bytes %d–%d of %d", page.SinceByte, page.NextByte, d.TotalBytes))
	}
	return facts(said...)
}

// CommandMetadata is the complete status of a command, for an opened row.
func CommandMetadata(result command.Result) string {
	d := result.OutputDescriptor
	parts := []string{string(d.Status)}
	if result.ExitCode != nil {
		parts = append(parts, fmt.Sprintf("exit %d", *result.ExitCode))
	} else if result.TaskID == "" && d.Status == command.Killed {
		parts = append(parts, "exit unavailable")
	}
	if d.Handle != "" {
		parts = append(parts, "handle "+d.Handle)
	} else if result.SessionID > 0 {
		parts = append(parts, fmt.Sprintf("session %d", result.SessionID))
	}
	if result.Page != nil {
		parts = append(parts, fmt.Sprintf("bytes %d–%d of %d", result.Page.SinceByte, result.Page.NextByte, d.TotalBytes))
		if result.Page.HasMore {
			parts = append(parts, fmt.Sprintf("more available at byte %d", result.Page.NextByte))
		}
	} else if d.TotalBytes > 0 {
		parts = append(parts, fmt.Sprintf("%d output bytes", d.TotalBytes))
	}
	if d.OmittedBytes > 0 {
		parts = append(parts, fmt.Sprintf("%d bytes omitted", d.OmittedBytes))
	}
	return strings.Join(parts, " · ")
}

// CommandDetails is what an opened command says besides its output. paths names
// the project: a command in its folder does not repeat it.
func CommandDetails(result command.Result, paths *rendering.ProjectPaths) string {
	var details []string
	if strings.Contains(strings.TrimSpace(result.Command), "\n") { // the title has a command of one line
		details = append(details, "Command:\n"+result.Command)
	}
	if folder := paths.Relative(result.CWD); folder != "" && folder != "." {
		details = append(details, "Folder: "+ui.ShortPath(folder))
	}
	if result.PID > 0 {
		details = append(details, fmt.Sprintf("PID: %d", result.PID))
	}
	details = append(details, "Status: "+CommandMetadata(result))
	if len(result.OutputDescriptor.ShownRanges) > 1 || result.OutputDescriptor.OmittedBytes > 0 {
		var ranges []string
		for _, r := range result.OutputDescriptor.ShownRanges {
			ranges = append(ranges, fmt.Sprintf("%d–%d", r.StartByte, r.EndByte))
		}
		details = append(details, "Shown byte ranges: "+strings.Join(ranges, ", "))
	}
	if result.OutputDescriptor.RetentionError != "" {
		details = append(details, "Output retention failed: "+result.OutputDescriptor.RetentionError)
	}
	return strings.Join(details, "\n")
}
