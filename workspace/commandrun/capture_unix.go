//go:build !windows

package commandrun

import "os"

func newCaptureFile(dir string) (*os.File, error) {
	file, err := os.CreateTemp(dir, ".crude-output-*")
	if err != nil {
		return nil, err
	}
	// Remove the name before writing even one byte. Last close, including
	// process exit, releases the file; a command cannot replace the capture.
	if err := os.Remove(file.Name()); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}
