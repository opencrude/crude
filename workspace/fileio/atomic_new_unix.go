//go:build linux || darwin

package fileio

func moveFileNoReplace(from, to string, check func() error) error {
	if err := checkAtomicPrecondition(check); err != nil {
		return err
	}

	return moveDirectoryNoReplace(from, to)
}
