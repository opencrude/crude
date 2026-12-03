package fileio

func moveFileNoReplace(from, to string, check func() error) error {
	if check != nil {
		path, err := windowsFullPath(from)
		if err != nil {
			return err
		}
		id, err := captureRenameIdentity(path, true)
		if err != nil {
			return err
		}
		defer id.release()
		if err := checkAtomicPrecondition(check); err != nil {
			return err
		}
		if err := sameRenameFile(path, id.guard, id); err != nil {
			return err
		}
	}

	return moveDirectoryNoReplace(from, to)
}
