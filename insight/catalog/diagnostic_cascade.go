package catalog

import "strings"

// DiagnosticCascade joins a blocked analysis and its known follow-ons in one
// file report. Without the anchor these findings remain independent results.
type DiagnosticCascade struct {
	Anchor    DiagnosticMatch   `json:"anchor"`
	FollowOns []DiagnosticMatch `json:"follow_ons"`
}

// DiagnosticMatch identifies the server's literal report, not any similar
// error elsewhere in the workspace.
type DiagnosticMatch struct {
	Source string `json:"source"`
	Code   string `json:"code,omitempty"`
	Prefix string `json:"prefix"`
}

func (m DiagnosticMatch) valid() bool {
	return m.Source != "" && len(m.Source) <= 64 && !strings.ContainsAny(m.Source, "\n\r\x00") &&
		len(m.Code) <= 64 && !strings.ContainsAny(m.Code, "\n\r\x00") &&
		m.Prefix != "" && len(m.Prefix) <= 256 && !strings.ContainsAny(m.Prefix, "\n\r\x00")
}
