package langserver

import (
	"slices"
	"strings"

	"crude/insight/catalog"
	"crude/insight/facts"
	"crude/types/insight"
)

func (state *lspClientState) normalizeDiagnosticSites(in []insight.LSPDiagnostic) []insight.LSPDiagnostic {
	return condenseDiagnosticCascade(joinDiagnosticSites(in, state.joinedDiagnosticSources), state.diagnosticCascade)
}

func condenseDiagnosticCascade(in []insight.LSPDiagnostic, rule *catalog.DiagnosticCascade) []insight.LSPDiagnostic {
	if rule == nil {
		return in
	}
	matches := func(d insight.LSPDiagnostic, r catalog.DiagnosticMatch) bool {
		return (d.Severity == insight.DiagError || d.Severity == 0) && d.Source == r.Source &&
			(r.Code == "" || d.Code == r.Code) && strings.HasPrefix(d.Message, r.Prefix)
	}
	anchor := slices.IndexFunc(in, func(d insight.LSPDiagnostic) bool { return matches(d, rule.Anchor) })
	if anchor < 0 {
		return in
	}
	// A blocked analyzer cannot prove that its follow-ons are source errors.
	// Preserve the compiler output but leave unrelated errors unchanged.
	summary := in[anchor]
	summary.Severity = insight.DiagInfo
	var message strings.Builder
	const lead = "Build blocked.\n\n"
	if len(summary.Message) <= facts.MaxTextBytes-len(lead) {
		message.WriteString(lead)
	}
	message.WriteString(summary.Message)
	out := make([]insight.LSPDiagnostic, 0, len(in))
	out = append(out, summary)
	for i, d := range in {
		if i == anchor {
			continue
		}
		if matches(d, rule.Anchor) || slices.ContainsFunc(rule.FollowOns, func(r catalog.DiagnosticMatch) bool { return matches(d, r) }) {
			if len(d.Message) <= facts.MaxTextBytes-message.Len()-2 {
				message.WriteString("\n\n")
				message.WriteString(d.Message)
				continue
			}
			d.Severity = insight.DiagInfo // keep overflow text without counting it as an error
		}
		out = append(out, d)
	}
	out[0].Message = message.String()
	return out
}

// A multi-target compiler can report one rule at the same source site with a
// different type display in each target. Keep each message but count the
// site once. Never join different severities, codes, ranges or producers.
func joinDiagnosticSites(in []insight.LSPDiagnostic, sources []string) []insight.LSPDiagnostic {
	if len(sources) == 0 || len(in) < 2 {
		return in
	}
	var out []insight.LSPDiagnostic
	indexes := make(map[insight.LSPDiagnostic]int)
	var variants map[int][]string
	for i, d := range in {
		if d.Code != "" && slices.Contains(sources, d.Source) {
			key := d
			key.Message = ""
			if at, ok := indexes[key]; ok {
				if out == nil {
					out = slices.Clone(in[:i])
					variants = make(map[int][]string)
				}
				msgs := variants[at]
				if msgs == nil {
					msgs = []string{out[at].Message}
				}
				if !slices.Contains(msgs, d.Message) {
					variants[at] = append(msgs, d.Message)
				}
				continue
			}
			at := i
			if out != nil {
				at = len(out)
			}
			indexes[key] = at
		}
		if out != nil {
			out = append(out, d)
		}
	}
	if out == nil {
		return in
	}
	for index, msgs := range variants {
		out[index].Message = strings.Join(msgs, "\n")
	}
	return out
}
