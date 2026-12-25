package docconv

import (
	"errors"
	"io"
)

// convert always fails: the core converts documents, not a browser shell.
func convert(io.ReadSeeker, hints) (string, error) { return "", errors.ErrUnsupported }
