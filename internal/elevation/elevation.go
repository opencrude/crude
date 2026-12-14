// Package elevation reports whether this process runs with administrator
// (Windows) or root (Unix) rights, and lowers those rights to the same
// account's standard rights when the operating system keeps them. Crude starts
// with the least rights the account has, so a window that a user opened as
// administrator and a normal window share one core and the same files.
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
