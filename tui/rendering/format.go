package rendering

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"crude/agent/tools"
	"crude/types/statuscenter"
)

func PascalCaseTool(name string) string {
	name = tools.DisplayToolName(name)
	parts := strings.Split(name, "_")
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

func FormatTokens(n int) string {
	return FormatCount(n)
}

func FormatCount(n int) string {
	switch {
	case n >= 1000000:
		return oneDecimal(float64(n)/1000000) + "M"
	case n >= 1000:
		return oneDecimal(float64(n)/1000) + "K"
	}
	return strconv.Itoa(n)
}

// FormatWindow writes the size of a model's context or answer as its maker
// does: 1048576 is "1M", 65536 is "64K" and 1050000 is "1.05M".
func FormatWindow(n int) string {
	switch {
	case n >= 1<<20 && n%(1<<20) == 0:
		return strconv.Itoa(n>>20) + "M"
	case n >= 1000000:
		text := strconv.FormatFloat(float64(n)/1000000, 'f', 2, 64)
		return strings.TrimSuffix(strings.TrimRight(text, "0"), ".") + "M"
	case n >= 1<<10 && n%(1<<10) == 0 && n%1000 != 0:
		return strconv.Itoa(n>>10) + "K"
	}
	return FormatCount(n)
}

// oneDecimal drops a decimal that says nothing: "1.5" and "1", never "1.0".
func oneDecimal(v float64) string {
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0")
}

// FormatBytes renders an exact byte count compactly using binary thresholds
// and the user-facing B/KB/MB/GB labels used by transfer progress rows.
func FormatBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	const (
		kb = int64(1024)
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case n >= gb:
		return formatByteUnit(n, gb, "GB")
	case n >= mb:
		return formatByteUnit(n, mb, "MB")
	case n >= kb:
		return formatByteUnit(n, kb, "KB")
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatByteUnit(value, unit int64, suffix string) string {
	scaled := float64(value) / float64(unit)
	if scaled == float64(int64(scaled)) || scaled >= 10 {
		return fmt.Sprintf("%.0f %s", scaled, suffix)
	}
	return fmt.Sprintf("%.1f %s", scaled, suffix)
}

func FormatDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	secs := d.Seconds()
	if secs < 0.1 {
		return "<0.1s"
	}
	if secs < 1.0 {
		return fmt.Sprintf("%.1fs", secs)
	}
	// Longer calls use the same compact units as thinking: "3m 54s".
	return FormatThinkingDuration(d)
}

// FormatThinkingDuration renders a compact human duration for thinking
// blocks: "42s", "2m 10s", "1h 03m 05s".
func FormatThinkingDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < time.Second {
		return "<1s"
	}
	secs := int(d.Seconds())
	hours := secs / 3600
	mins := (secs % 3600) / 60
	rem := secs % 60
	switch {
	case hours > 0:
		return fmt.Sprintf("%dh %02dm %02ds", hours, mins, rem)
	case mins > 0:
		return fmt.Sprintf("%dm %02ds", mins, rem)
	default:
		return fmt.Sprintf("%ds", rem)
	}
}

func ToolLabel(tool, argsSummary string) string {
	if argsSummary != "" {
		return fmt.Sprintf("%s %s", tool, argsSummary)
	}
	return tool
}

func FormatTimeLabel(t time.Time) string {
	// Wire timestamps are UTC; SQLite hydration may carry time.Local. Paint
	// the same instant in the viewer's zone regardless of its source encoding.
	t = t.Local()
	timeStr := t.Format("15:04")
	now := time.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if t.After(todayStart) {
		return "today at " + timeStr
	}
	yesterdayStart := todayStart.Add(-24 * time.Hour)
	if t.After(yesterdayStart) {
		return "yesterday at " + timeStr
	}
	return t.Format("01/02") + " " + timeStr
}

func FormatCost(cost float64) string {
	switch {
	case cost >= 1.0:
		return fmt.Sprintf("$%.2f", cost)
	case cost >= 0.01:
		return fmt.Sprintf("$%.4f", cost)
	case cost >= 0.0001:
		return fmt.Sprintf("$%.5f", cost)
	case cost > 0:
		return fmt.Sprintf("$%.6f", cost)
	default:
		return ""
	}
}

// HasUsageCost reports whether there is an amount to show. A known zero
// is a price. A subtotal below one cent says nothing about the full cost.
func HasUsageCost(cost statuscenter.CostValue) bool {
	return cost.USD >= 0.01 || cost.Known && cost.Confidence != statuscenter.ConfidencePartial
}

// FormatUsageCost is the compact cost for headers and collapsed rows. It
// marks a subtotal with "≥" and a missing price with "$?", so a partial
// amount never looks complete and a missing price never looks free. Detail
// views explain the mark in words.
func FormatUsageCost(cost statuscenter.CostValue) string {
	if !HasUsageCost(cost) {
		return "$?"
	}
	amount := "<$0.01"
	if cost.USD <= 0 || cost.USD >= 0.01 {
		amount = fmt.Sprintf("$%.2f", cost.USD)
	}
	switch {
	case !cost.Known || cost.Confidence == statuscenter.ConfidencePartial:
		return "≥" + amount
	case cost.USD > 0 && cost.USD < 0.01:
		return amount
	case cost.Confidence == statuscenter.ConfidenceEstimated:
		return "~" + amount
	case cost.Confidence == statuscenter.ConfidenceUpperBound:
		return "≤" + amount
	default:
		return amount
	}
}
