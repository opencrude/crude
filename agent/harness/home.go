package harness

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"crude/agent/provider"
)

// shareHome puts the person's folder for an agent program in dir: Crude's
// changed files, and links to everything else. The person's own files stay as
// they are. Crude does it at each start of the program, so that what the
// person changed or added since is there too.
func shareHome(home provider.AgentHome, dir string) error {
	parent := os.Getenv(home.Env)
	if parent == "" {
		var err error
		if parent, err = os.UserHomeDir(); err != nil {
			return err
		}
	}
	source, target := filepath.Join(parent, home.Name), filepath.Join(dir, home.Name)
	if err := os.MkdirAll(target, 0o700); err != nil {
		return err
	}
	for name, changes := range home.Changes {
		data, err := os.ReadFile(filepath.Join(source, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if data, err = provider.ChangeAgentFile(data, changes); err != nil {
			return err
		}
		if err := writeFileAtomic(filepath.Join(target, name), data, 0o600); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(source)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		if _, changed := home.Changes[entry.Name()]; changed {
			continue
		}
		// One file that cannot be linked, for example because a program holds
		// it, does not stop the agent.
		_ = shareEntry(filepath.Join(source, entry.Name()), filepath.Join(target, entry.Name()))
	}
	return nil
}

// shareEntry makes target show the same file or folder as source. What the
// agent made itself in the place of a link stays, unless the person's file is
// newer.
func shareEntry(source, target string) error {
	from, err := os.Stat(source)
	if err != nil || !from.IsDir() && !from.Mode().IsRegular() {
		return err
	}
	if to, err := os.Stat(target); err == nil {
		if os.SameFile(from, to) {
			return nil
		}
		link, err := os.Lstat(target)
		if err != nil {
			return err
		}
		isLink := link.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0
		if !isLink && (to.IsDir() || from.IsDir() || !from.ModTime().After(to.ModTime())) {
			return nil
		}
		if err := os.Remove(target); err != nil {
			return err
		}
	} else if _, err := os.Lstat(target); err == nil {
		// The link points to something that is gone.
		if err := os.Remove(target); err != nil {
			return err
		}
	}
	if from.IsDir() {
		return linkFolder(source, target)
	}
	return linkFile(source, target)
}
