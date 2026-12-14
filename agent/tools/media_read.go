package tools

import (
	"fmt"
	"io"
	"os"

	"crude/workspace/fileio"
)

// readMediaBounded reads a media file, refusing when it exceeds maxBytes.
func readMediaBounded(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("refusing to follow symlink %s — resolve the actual file path instead", path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing to read non-regular media file %s", path)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("file too large: %s (%d bytes, max %d)", path, info.Size(), maxBytes)
	}
	f, err := fileio.OpenReadSharedDelete(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("media file changed before opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file too large: %s (max %d)", path, maxBytes)
	}
	return data, err
}

func fileSizeOf(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}
