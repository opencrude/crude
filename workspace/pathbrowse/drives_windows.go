package pathbrowse

import "golang.org/x/sys/windows"

// Drives returns assigned roots on the browsing host. Do not probe a drive:
// an offline share or an empty card reader must not delay the other choices.
func Drives() []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var roots []string
	for i := range 26 {
		if mask&(1<<i) != 0 {
			roots = append(roots, string(rune('A'+i))+`:\`)
		}
	}
	return roots
}
