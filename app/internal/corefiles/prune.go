package corefiles

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A starting core or a scheduled restart may still need a recent image.
const imageKeep = 24 * time.Hour

// PruneImages removes core images of other builds that no process runs
// and that no starter used in imageKeep.
func PruneImages(home string) (int, int64) {
	own, err := os.Executable()
	if err != nil {
		return 0, 0
	}
	dir := ImageDir(home)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	count, size := 0, int64(0)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, imagePrefix) || strings.EqualFold(name, filepath.Base(own)) {
			continue
		}
		info, err := entry.Info()
		if err != nil || time.Since(lastImageUse(info)) < imageKeep {
			continue
		}
		path := filepath.Join(dir, name)
		if imageInUse(path) {
			continue
		}
		// Windows refuses to delete a running program; that image stays.
		if os.Remove(path) == nil {
			count++
			size += info.Size()
		}
	}
	return count, size
}
