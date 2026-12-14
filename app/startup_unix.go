//go:build !windows

package app

import (
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"crude/internal/buildinfo"
)

// PrepareProcess runs before the console, core, crash reporter or profile
// opens. Root that uses another account's profile continues as that account.
// sudo can keep the caller's HOME (sudo -E, or a sudoers policy). Root would
// then create files in that profile that its owner cannot read or write, and
// the owner's next start would fail. Root with its own home (sudo -i, SSH as
// root) keeps root. Crude never refuses to start because of its rights.
func PrepareProcess(args []string) (int, bool) {
	if os.Geteuid() != 0 || (len(args) == 1 && (args[0] == "--version" || args[0] == "-version" || args[0] == "--help" || args[0] == "-h")) {
		return 0, false
	}
	home, err := buildinfo.Home()
	if err != nil {
		return 0, false
	}
	owner, ok := profileOwner(home)
	if !ok || !owner.isCaller(home) {
		return 0, false
	}
	// SelectHome has not run yet. A development launch must not touch the
	// installed profile, even when the development home does not exist yet.
	if buildinfo.Development() && os.Getenv(buildinfo.HomeEnv) == "" {
		home = filepath.Join(home, buildinfo.DevelopmentProfile)
	}
	// Earlier versions running as root left root-owned items in this profile.
	_, _ = repairProfileOwnership(DataDir(home), owner)
	_ = continueAsOwner(owner)
	// Root keeps running only when the system refuses the change. The repair
	// above runs again on the next start as root.
	return 0, false
}

type profileAccount struct {
	uid, gid   int
	groups     []int
	name, home string
}

// Do not choose an account from an arbitrary CRUDE_HOME. The caller must
// match sudo's user, the real uid, or the account's own login directory.
func (a profileAccount) isCaller(home string) bool {
	if uid := os.Getuid(); uid != 0 {
		return uid == a.uid
	}
	if uid := os.Getenv("SUDO_UID"); uid != "" {
		return uid == strconv.Itoa(a.uid)
	}
	return a.home != "" && filepath.Clean(home) == filepath.Clean(a.home)
}

// profileOwner returns the account that owns home when that account is not
// root.
func profileOwner(home string) (profileAccount, bool) {
	info, err := os.Stat(home)
	if err != nil {
		return profileAccount{}, false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || stat.Uid == 0 {
		return profileAccount{}, false
	}
	account := profileAccount{uid: int(stat.Uid), gid: int(stat.Gid), name: strconv.FormatUint(uint64(stat.Uid), 10)}
	found, err := user.LookupId(account.name)
	if err != nil {
		return profileAccount{}, false
	}
	account.home, account.name = found.HomeDir, found.Username
	gid, err := strconv.Atoi(found.Gid)
	if err != nil {
		return profileAccount{}, false
	}
	account.gid = gid
	if ids, err := found.GroupIds(); err == nil {
		for _, id := range ids {
			if gid, err := strconv.Atoi(id); err == nil {
				account.groups = append(account.groups, gid)
			}
		}
	}
	if len(account.groups) == 0 {
		account.groups = []int{account.gid}
	}
	return account, true
}

// repairProfileOwnership repairs only the selected directory and its ordinary
// files. Pin each identity through Chown. Do not follow links, change a file
// with another name outside the tree, or descend into another filesystem.
func repairProfileOwnership(dataDir string, owner profileAccount) (int, error) {
	before, err := os.Lstat(dataDir)
	if err != nil || !before.IsDir() {
		return 0, err
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(before, opened) {
		return 0, os.ErrPermission
	}
	device := opened.Sys().(*syscall.Stat_t).Dev
	changed := 0
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, err := entry.Info()
		if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
			return nil
		}
		stat := info.Sys().(*syscall.Stat_t)
		if stat.Dev != device || stat.Uid != 0 && int(stat.Uid) != owner.uid {
			if info.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if stat.Uid != 0 || !info.IsDir() && stat.Nlink != 1 {
			return nil
		}
		file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil
		}
		defer func() { _ = file.Close() }()
		current, err := file.Stat()
		if err != nil || !os.SameFile(info, current) {
			return nil
		}
		now := current.Sys().(*syscall.Stat_t)
		if now.Uid == 0 && (current.IsDir() || now.Nlink == 1) && file.Chown(owner.uid, owner.gid) == nil {
			changed++
		}
		return nil
	})
	return changed, err
}

// continueAsOwner replaces this process with the same command run as owner.
// It returns only when the change failed.
func continueAsOwner(owner profileAccount) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := syscall.Setgroups(owner.groups); err != nil {
		return err
	}
	if err := syscall.Setgid(owner.gid); err != nil {
		return err
	}
	if err := syscall.Setuid(owner.uid); err != nil {
		return err
	}
	return syscall.Exec(exe, os.Args, ownerEnvironment(os.Environ(), owner))
}

// ownerEnvironment names owner as the user and drops a runtime directory that
// belongs to another account, which owner cannot use.
func ownerEnvironment(environ []string, owner profileAccount) []string {
	env := make([]string, 0, len(environ)+2)
	for _, value := range environ {
		key, dir, _ := strings.Cut(value, "=")
		switch key {
		case "USER", "LOGNAME":
			continue
		case "HOME":
			if owner.home != "" && os.Getenv(buildinfo.HomeEnv) != "" {
				value = "HOME=" + owner.home
			}
		case "XDG_RUNTIME_DIR":
			if info, err := os.Stat(dir); err != nil || info.Sys().(*syscall.Stat_t).Uid != uint32(owner.uid) {
				continue
			}
		}
		env = append(env, value)
	}
	return append(env, "USER="+owner.name, "LOGNAME="+owner.name)
}
