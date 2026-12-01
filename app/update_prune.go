package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"crude/internal/logger"
)

// Each update leaves files that only matter for a short time: the core
// image of the earlier build and the backup that the startup data update
// takes. The core removes them once nothing uses them, so updates do not
// fill the disk.
const (
	// coreImageKeep protects an image that a starting core or a scheduled
	// restart may still need.
	coreImageKeep = 24 * time.Hour
	// updateBackupKeep is how long the newest data-update backup stays.
	// Older backups go when a newer update finishes.
	updateBackupKeep = 14 * 24 * time.Hour
)

// pruneUpdateLeftovers runs once in a starting core, after it holds the
// lifetime lock and before its updater starts.
func pruneUpdateLeftovers(home string, lg *logger.ProcessLog) {
	_ = os.RemoveAll(filepath.Join(DataDir(home), "updates"))
	if count, size := pruneCoreImages(home); count > 0 {
		lg.Info("UPDATE", "old_core_images_removed", "count", count, "bytes", size)
	}
	if count, size := pruneUpdateBackups(home, time.Now()); count > 0 {
		lg.Info("UPDATE", "old_update_backups_removed", "count", count, "bytes", size)
	}
}

// pruneCoreImages removes core images of other builds that no process runs
// and that no starter used in coreImageKeep.
func pruneCoreImages(home string) (int, int64) {
	own, err := os.Executable()
	if err != nil {
		return 0, 0
	}
	dir := CoreImageDir(home)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	count, size := 0, int64(0)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, coreImagePrefix) || strings.EqualFold(name, filepath.Base(own)) {
			continue
		}
		info, err := entry.Info()
		if err != nil || time.Since(coreImageLastUsed(info)) < coreImageKeep {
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

// pruneUpdateBackups keeps only the newest backup of a startup data update,
// and that one only for updateBackupKeep.
func pruneUpdateBackups(home string, now time.Time) (int, int64) {
	dir := filepath.Join(DataDir(home), "backups")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	type backup struct {
		name string
		mod  time.Time
	}
	var backups []backup
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "update-") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		backups = append(backups, backup{entry.Name(), info.ModTime()})
	}
	// Names hold the time of the update, so the last name is the newest.
	slices.SortFunc(backups, func(a, b backup) int { return strings.Compare(b.name, a.name) })
	count, size := 0, int64(0)
	for i, b := range backups {
		if i == 0 && now.Sub(b.mod) < updateBackupKeep {
			continue
		}
		path := filepath.Join(dir, b.name)
		bytes := treeSize(path)
		if os.RemoveAll(path) == nil {
			count++
			size += bytes
		}
	}
	return count, size
}

func treeSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}
