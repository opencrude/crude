package ui

import (
	"strconv"
	"strings"

	"crude/types/insight"
)

// DiagnosticGlyph is the compact severity marker used by the gutter and readers.
func DiagnosticGlyph(severity int, nerd bool) string {
	if nerd {
		switch severity {
		case insight.DiagError:
			return ErrorIcon.Nerd
		case insight.DiagWarning:
			return WarningIcon.Nerd
		case insight.DiagInfo:
			return InfoIcon.Nerd
		default:
			return LightbulbIcon.Nerd
		}
	}
	switch severity {
	case insight.DiagError:
		return "E"
	case insight.DiagWarning:
		return "W"
	case insight.DiagInfo:
		return "I"
	default:
		return "H"
	}
}

// DiagnosticCount keeps the number and severity together in compact displays.
func DiagnosticCount(severity, n int, nerd bool) string {
	if n <= 0 {
		return ""
	}
	icon := ActionIcon{Text: DiagnosticGlyph(severity, false), Nerd: DiagnosticGlyph(severity, true)}
	return icon.Count(nerd, strconv.Itoa(n))
}

// DiagnosticSummary formats the aggregate editor, tree and workspace counts.
// These projections count hints and information together.
func DiagnosticSummary(errs, warnings, info int, nerd bool) string {
	var parts [3]string
	n := 0
	for i, count := range [...]int{errs, warnings, info} {
		if count > 0 {
			parts[n] = DiagnosticCount(i+1, count, nerd)
			n++
		}
	}
	return strings.Join(parts[:n], " ")
}

func DiagnosticColor(severity int) SemanticColor {
	switch severity {
	case insight.DiagError:
		return ColorError
	case insight.DiagWarning:
		return ColorWarning
	case insight.DiagInfo:
		return ColorAccent2
	default:
		return ColorMuted
	}
}
