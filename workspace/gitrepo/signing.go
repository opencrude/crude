package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"crude/workspace/fileio"
)

// SigningValue is the last effective assignment. Empty Origin means unset.
type SigningValue struct{ Value, Scope, Origin string }

// SigningSettings is a read of Git's complete configuration precedence.
type SigningSettings struct {
	Commit, Tag, Format, Key SigningValue
	Token                    string
}

// SigningEdit changes one local assignment. Unset reveals inherited values.
type SigningEdit struct {
	Name, Value string
	Unset       bool
}

// ErrSigningStale reports that the reviewed configuration changed.
var ErrSigningStale = errors.New("the Git settings changed in the meantime. Open this again")

// ErrSigningEdit indicates an unsupported setting or invalid value.
var ErrSigningEdit = errors.New("this signing setting is not valid for Git")

func (s *SigningSettings) field(name string) *SigningValue {
	switch name {
	case "commit.gpgsign":
		return &s.Commit
	case "tag.gpgsign":
		return &s.Tag
	case "gpg.format":
		return &s.Format
	case "user.signingkey":
		return &s.Key
	}
	return nil
}

type signingConfig struct {
	settings   SigningSettings
	root, path string
	data       []byte
	mode       os.FileMode
}

func (s *Service) signingConfig(ctx context.Context) (signingConfig, error) {
	var c signingConfig
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return c, err
	}
	c.root = root
	path, err := gitNative(ctx, root, nil, nil, "rev-parse", "--path-format=absolute", "--git-path", "config")
	if err != nil {
		return c, err
	}
	c.path = filepath.FromSlash(strings.TrimSuffix(string(path), "\n"))
	info, err := os.Lstat(c.path)
	if err != nil {
		return c, err
	}
	if !info.Mode().IsRegular() || info.Size() > gitComparisonLimit {
		return c, ErrSigningEdit
	}
	c.mode = info.Mode().Perm()
	c.data, err = os.ReadFile(c.path)
	if err != nil {
		return c, err
	}
	out, err := gitNative(ctx, root, nil, nil, "config", "--includes", "--null", "--show-scope", "--show-origin", "--list")
	if err != nil {
		return c, err
	}
	// Only the four signing values leave the engine. Bind all resolved input
	// (including inherited files) and the literal local file to the next edit.
	c.settings.Token = s.reviewSeal("signing", root, c.path, string(c.data), string(out), c.mode.String())
	for len(out) > 0 {
		var fields [3]string
		for i := range fields {
			part, rest, ok := bytes.Cut(out, []byte{0})
			if !ok {
				return c, ErrSigningEdit
			}
			fields[i] = string(part)
			out = rest
		}
		name, value, explicit := strings.Cut(fields[2], "\n")
		field := c.settings.field(name)
		if field == nil {
			continue
		}
		if !explicit {
			value = "true"
		}
		*field = SigningValue{Value: value, Scope: fields[0], Origin: fields[1]}
	}
	return c, nil
}

// ReadSigningSettings returns explicit values and their scope and source.
func (s *Service) ReadSigningSettings(ctx context.Context) (SigningSettings, error) {
	if err := s.lock(ctx); err != nil {
		return SigningSettings{}, err
	}
	defer s.unlock()
	c, err := s.signingConfig(ctx)
	return c.settings, err
}

// ApplySigningSettings edits a private copy with Git's parser. The lock and
// final preimage check publish the entire batch or none of it. Includes are
// never written, even when they supply the effective value.
func (s *Service) ApplySigningSettings(ctx context.Context, token string, edits []SigningEdit) error {
	if len(edits) < 1 || len(edits) > 4 {
		return ErrSigningEdit
	}
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	c, err := s.signingConfig(ctx)
	if err != nil {
		return err
	}
	if c.settings.Token != token {
		return ErrSigningStale
	}
	lock := c.path + ".lock"
	stage, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	identity, err := stage.Stat()
	if err != nil {
		_ = stage.Close()
		return err
	}
	// The rename releases config.lock. A competing writer may already have
	// created its own lock by the time our cleanup runs.
	defer func() {
		_ = stage.Close()
		if current, e := os.Lstat(lock); e == nil && os.SameFile(identity, current) {
			_ = os.Remove(lock)
		}
	}()
	dir, err := os.MkdirTemp("", "crude-signing-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "config")
	if err = os.WriteFile(tmp, c.data, 0600); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, edit := range edits {
		name := strings.ToLower(edit.Name)
		value := edit.Value
		if c.settings.field(name) == nil || seen[name] || !utf8.ValidString(value) || strings.ContainsAny(value, "\r\n\x00") {
			return ErrSigningEdit
		}
		seen[name] = true
		args := []string{"config", "--file", tmp, "--no-includes"}
		if edit.Unset {
			args = append(args, "--unset-all", "--", name)
		} else {
			switch name {
			case "commit.gpgsign", "tag.gpgsign":
				if value != "true" && value != "false" {
					return ErrSigningEdit
				}
			case "gpg.format":
				if value != "openpgp" && value != "ssh" && value != "x509" {
					return ErrSigningEdit
				}
			case "user.signingkey":
				if strings.TrimSpace(value) == "" {
					return ErrSigningEdit
				}
			}
			args = append(args, "--replace-all", "--", name, value)
		}
		if _, err = gitNative(ctx, c.root, nil, nil, args...); err != nil {
			if exit, ok := errors.AsType[*exec.ExitError](err); edit.Unset && ok && exit.ExitCode() == 5 {
				continue
			}
			return fmt.Errorf("%w: %w", ErrSigningEdit, err)
		}
	}
	data, err := os.ReadFile(tmp)
	if err != nil {
		return err
	}
	if bytes.Equal(data, c.data) {
		return ctx.Err()
	}
	if _, err = stage.Write(data); err != nil {
		return err
	}
	if err = stage.Chmod(c.mode); err != nil {
		return err
	}
	if err = stage.Sync(); err != nil {
		return err
	}
	if err = stage.Close(); err != nil {
		return err
	}
	return fileio.CommitAtomicFileChecked(lock, c.path, func() error {
		if current, e := os.Lstat(lock); e != nil || !os.SameFile(identity, current) {
			return ErrSigningStale
		}
		fresh, err := s.signingConfig(ctx)
		if err != nil {
			return err
		}
		if token != fresh.settings.Token {
			return ErrSigningStale
		}
		return ctx.Err()
	})
}
