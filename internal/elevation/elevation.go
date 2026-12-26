// Package elevation reports the process rights and supports a per-user
// installation with the same account's standard token.
package elevation

import "runtime"

// Title adds the name of this process's extra rights to a window title, as
// other IDEs do: "Crude [Administrator]" on Windows, "Crude [Superuser]" for
// root. A process with standard rights keeps the title unchanged.
func Title(title string) string {
	if !Elevated() {
		return title
	}
	if runtime.GOOS == "windows" {
		return title + " [Administrator]"
	}
	return title + " [Superuser]"
}
