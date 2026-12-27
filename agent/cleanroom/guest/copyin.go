package guest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// baselineEntry is one copied-in path: a regular file with its digest, or a
// symbolic link with its target. Folders are not recorded.
type baselineEntry struct {
	Hash       string `json:"hash,omitempty"`
	Link       string `json:"link,omitempty"`
	Executable bool   `json:"executable,omitempty"`
}

// baseline maps workspace paths (forward slashes) to what the guest copied in.
type baseline map[string]baselineEntry

// PrepareWorkspace copies the read-only project into the workspace, as the
// launcher's first start does. Tests that skip the launcher use it.
func PrepareWorkspace(layout Layout) error { return prepareWorkspace(layout) }

// prepareWorkspace copies the read-only project into the workspace on the
// first start. The baseline file marks a finished copy: a copy that stopped
// part way starts again from an empty workspace.
func prepareWorkspace(layout Layout) error {
	unlock, err := lockState(layout.State)
	if err != nil {
		return fmt.Errorf("prepare the clean room's state folder: %w", err)
	}
	defer unlock()
	if _, err := os.Stat(layout.baselinePath()); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.RemoveAll(layout.Workspace); err != nil {
		return fmt.Errorf("clear the unfinished workspace copy: %w", err)
	}
	if err := os.MkdirAll(layout.Workspace, 0o755); err != nil {
		return err
	}
	recorded, err := copyTree(layout.Source, layout.Workspace)
	if err != nil {
		return fmt.Errorf("copy the project into the clean room: %w", err)
	}
	data, err := json.Marshal(recorded)
	if err != nil {
		return err
	}
	temporary := layout.baselinePath() + ".tmp"
	if err := os.WriteFile(temporary, data, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, layout.baselinePath())
}

// copyTree copies regular files, folders and symbolic links. Sockets,
// devices and pipes stay behind: a project has no use for them in a copy.
func copyTree(source, target string) (baseline, error) {
	recorded := baseline{}
	err := filepath.WalkDir(source, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, name)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		key := filepath.ToSlash(rel)
		destination := filepath.Join(target, rel)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch mode := info.Mode(); {
		case mode.IsDir():
			return os.MkdirAll(destination, mode.Perm()|0o700)
		case mode&fs.ModeSymlink != 0:
			link, err := os.Readlink(name)
			if err != nil {
				return err
			}
			recorded[key] = baselineEntry{Link: link}
			return os.Symlink(link, destination)
		case mode.IsRegular():
			hash, err := copyFile(name, destination, mode.Perm())
			if err != nil {
				return err
			}
			recorded[key] = baselineEntry{Hash: hash, Executable: mode.Perm()&0o111 != 0}
		}
		return nil
	})
	return recorded, err
}

func copyFile(source, target string, perm fs.FileMode) (string, error) {
	in, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm|0o600)
	if err != nil {
		return "", err
	}
	digest := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, digest), in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func readBaseline(layout Layout) (baseline, error) {
	data, err := os.ReadFile(layout.baselinePath())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("the clean room has not copied the project yet")
		}
		return nil, err
	}
	var recorded baseline
	if err := json.Unmarshal(data, &recorded); err != nil {
		return nil, fmt.Errorf("read the copied-in file list: %w", err)
	}
	return recorded, nil
}
