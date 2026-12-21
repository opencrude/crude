package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"crude/app/internal/corefiles"
	"crude/tui/viewmodel"
)

// A terminal accepting a launch is not proof that the new shell opened its
// tab. Move the same private file through request, claim and acknowledgement.
// No file paths are passed to a terminal command parser.
type windowArrival struct {
	Target  viewmodel.WindowTarget
	Expires time.Time
	path    string
}

func launchWindow(ctx context.Context, home string, target viewmodel.WindowTarget, start func(context.Context, string, string, []string) error) error {
	program, err := os.Executable()
	if err != nil {
		return err
	}
	dir := DataDir(home)
	if err := corefiles.ValidatePath(dir, true); err != nil {
		return err
	}
	if target.File != "" {
		info, err := os.Lstat(target.File)
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("choose a saved file")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	expires, _ := ctx.Deadline()
	data, err := json.Marshal(windowArrival{Target: target, Expires: expires})
	if err != nil {
		return err
	}
	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	id := hex.EncodeToString(nonce[:])
	path := filepath.Join(dir, "window-"+id)
	if err := publishRestartFile(path, data); err != nil {
		return err
	}
	defer func() {
		for _, suffix := range []string{"", ".claimed", ".ready"} {
			_ = os.Remove(path + suffix)
		}
	}()
	// Stat the handle, not the name. On Windows Lstat defers identity
	// lookup until SameFile, when the child has already renamed the file.
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	before, err := file.Stat()
	_ = file.Close()
	if err != nil {
		return err
	}
	if err := start(ctx, program, id, shellEnv(home)); err != nil {
		return err
	}
	tick := time.NewTicker(60 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			after, err := os.Lstat(path + ".ready")
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
				return errors.New("the window request changed")
			}
			if accepted, err := readRestartFile(path + ".ready"); err != nil || !bytes.Equal(accepted, data) {
				return errors.New("the new window accepted a different request")
			}
			return nil
		}
	}
}

func claimWindow(home, id string) (*windowArrival, error) {
	if _, err := hex.DecodeString(id); len(id) != 32 || err != nil {
		return nil, errors.New("invalid window request")
	}
	dir := DataDir(home)
	if err := corefiles.ValidatePath(dir, true); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "window-"+id)
	data, err := readRestartFile(path)
	if err != nil {
		return nil, err
	}
	var a windowArrival
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, err
	}
	t := a.Target
	if time.Now().After(a.Expires) || !filepath.IsAbs(t.Root) || (t.File == "") == (t.Agent == "") ||
		t.File != "" && !filepath.IsAbs(t.File) || t.FileOnly && t.File == "" || t.Anchor < 0 || t.Caret < 0 {
		return nil, errors.New("invalid or expired window request")
	}
	if err := os.Rename(path, path+".claimed"); err != nil {
		return nil, err
	}
	a.path = path
	return &a, nil
}

func (a *windowArrival) acknowledge() error {
	if time.Now().After(a.Expires) {
		return context.DeadlineExceeded
	}
	return os.Rename(a.path+".claimed", a.path+".ready")
}
