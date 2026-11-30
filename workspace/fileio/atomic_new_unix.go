//go:build linux || darwin

package fileio

func moveFileNoReplace(from, to string) error {
	return moveDirectoryNoReplace(from, to)
}
