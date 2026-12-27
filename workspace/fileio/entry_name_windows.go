package fileio

import (
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
)

// CheckName refuses a path that Windows would store under another name, or not
// at all: it drops dots and spaces at the end, takes the text after a colon as
// a stream of the file before it, opens devices for names such as NUL and
// replaces broken text. Without this check the write succeeds and the file
// that was asked for does not exist.
func CheckName(path string) error {
	for name := range strings.FieldsFuncSeq(path[len(filepath.VolumeName(path)):], func(r rune) bool { return r == '\\' || r == '/' }) {
		if name == "." || name == ".." {
			continue
		}
		wide, err := syscall.UTF16FromString(name)
		if err != nil || syscall.UTF16ToString(wide) != name || strings.Contains(name, ":") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") || !filepath.IsLocal(name) {
			return fmt.Errorf("the name %q does not work on Windows; choose another name", name)
		}
	}
	return nil
}
