package tools

// PermTagSuffix returns the visible permission suffix for a tool title line.
func PermTagSuffix(tag string) string {
	if tag == "" {
		return ""
	}
	switch tag {
	case "allowed":
		return "  Allowed"
	case "always":
		return "  Always allowed"
	case "auto":
		return "  Auto-approved"
	case "denied":
		return "  Denied"
	case "reviewer-allowed":
		return "  Reviewer approved"
	case "reviewer-denied":
		return "  Reviewer denied"
	default:
		return "  " + tag
	}
}
