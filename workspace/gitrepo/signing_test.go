package gitrepo

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReviewedSigningSettings(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	global := filepath.Join(t.TempDir(), "config héritée")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	const body = "[commit]\n gpgSign = false\n[user]\n signingkey = inherited\n"
	gitActionOK(t, os.WriteFile(global, []byte(body), 0600))
	read := func() SigningSettings { t.Helper(); v, e := s.ReadSigningSettings(ctx); gitActionOK(t, e); return v }
	v := read()
	if v.Commit.Scope != "global" || v.Commit.Value != "false" || v.Key.Value != "inherited" || v.Format.Origin != "" {
		t.Fatal(v)
	}
	edits := []SigningEdit{{Name: "commit.gpgsign", Value: "true"}, {Name: "tag.gpgsign", Value: "false"}, {Name: "gpg.format", Value: "ssh"}, {Name: "user.signingkey", Value: "clé privée"}}
	gitLogRun(t, root, "config", "unrelated.name", "value")
	if err := s.ApplySigningSettings(ctx, v.Token, edits); !errors.Is(err, ErrSigningStale) {
		t.Fatal(err)
	}
	gitActionOK(t, s.ApplySigningSettings(ctx, read().Token, edits))
	v = read()
	if v.Commit.Scope != "local" || v.Commit.Value != "true" || v.Tag.Value != "false" || v.Format.Value != "ssh" || v.Key.Value != "clé privée" {
		t.Fatal(v)
	}
	if err := s.ApplySigningSettings(ctx, v.Token, []SigningEdit{{Name: "commit.gpgsign", Value: "false"}, {Name: "core.editor", Value: "bad"}}); !errors.Is(err, ErrSigningEdit) || read() != v {
		t.Fatal("partial write", err)
	}
	gitActionOK(t, s.ApplySigningSettings(ctx, v.Token, []SigningEdit{{Name: "commit.gpgsign", Unset: true}, {Name: "user.signingkey", Unset: true}}))
	v = read()
	if v.Commit.Scope != "global" || v.Key.Value != "inherited" || gitLogRun(t, root, "config", "unrelated.name") != "value" {
		t.Fatal(v)
	}
	data, e := os.ReadFile(global)
	gitActionOK(t, e)
	if string(data) != body {
		t.Fatal("global config changed")
	}
}
