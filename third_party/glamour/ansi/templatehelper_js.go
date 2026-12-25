package ansi

import "strings"

// formatToken puts token into a style's format. The browser build has no
// text/template: that package makes the linker keep every exported method of
// the program. The bundled styles use only this field.
func formatToken(format string, token string) (string, error) {
	return strings.ReplaceAll(format, "{{.text}}", token), nil
}
