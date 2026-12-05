package gitrepo

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"crude/internal/testgit"
)

func TestGitPushURLReviewOnlyWritesPushURL(t *testing.T) {
	origin, ours, _ := remoteFixture(t)
	ctx := t.Context()
	service := New(ours)
	mirror := filepath.Join(t.TempDir(), "publish here.git")
	testgit.Must(t, ours, "config", "url."+mirror+".insteadOf", "publish:")
	testgit.Must(t, ours, "config", "url."+origin+".pushInsteadOf", "publish:")
	preview := func() PushURLPreview {
		t.Helper()
		p, err := service.PreviewPushURL(ctx, "origin", "publish:")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	initial := preview()
	if initial.FetchURL != origin || initial.OldPushURL != origin || initial.HasPushURL || initial.EffectivePushURL != mirror {
		t.Fatalf("initial push URL review = %+v", initial)
	}
	if err := testgit.Run(t, ours, "config", "--get", "remote.origin.pushurl"); err == nil {
		t.Fatal("preview saved a push URL")
	}
	testgit.Must(t, ours, "config", "remote.origin.url", "other-fetch.git")
	if err := service.SetPushURLReviewed(ctx, initial); !errors.Is(err, ErrPushURLPreviewStale) {
		t.Fatalf("stale fetch URL = %v", err)
	}
	current := preview()
	if err := service.SetPushURLReviewed(ctx, current); err != nil {
		t.Fatal(err)
	}
	if got := gitSelectionOutput(t, ours, "config", "--get", "remote.origin.url"); got != "other-fetch.git" {
		t.Fatalf("edit changed fetch URL: %q", got)
	}
	if got := gitSelectionOutput(t, ours, "remote", "get-url", "--push", "origin"); got != mirror {
		t.Fatalf("saved push destination = %q", got)
	}
	replace, err := service.PreviewPushURL(ctx, "origin", "second-push.git")
	if err != nil || !replace.HasPushURL || replace.OldPushURL != mirror {
		t.Fatalf("replacement push URL review = %+v, %v", replace, err)
	}
	if err := service.SetPushURLReviewed(ctx, replace); err != nil {
		t.Fatal(err)
	}
	if got := gitSelectionOutput(t, ours, "config", "--get-all", "remote.origin.pushurl"); got != "second-push.git" {
		t.Fatalf("replacement push URL = %q", got)
	}
	testgit.Must(t, ours, "config", "--add", "remote.origin.pushurl", "third-push.git")
	if _, err := service.PreviewPushURL(ctx, "origin", "new.git"); err == nil {
		t.Fatal("preview allowed replacing multiple explicit push destinations")
	}
}

func TestGitTagPushReviewedPinsObjectAndRemote(t *testing.T) {
	origin, ours, _ := remoteFixture(t)
	ctx := t.Context()
	service := New(ours)
	bare := filepath.Join(t.TempDir(), "selected publishing.git")
	testgit.Must(t, "", "init", "--bare", bare)
	testgit.Must(t, ours, "config", "remote.origin.pushurl", bare)
	testgit.Must(t, ours, "tag", "--annotate", "release/one", "--message=Reviewed release")
	testgit.Must(t, ours, "tag", "--annotate", "unreviewed", "--message=Do not send")
	preview := func() TagPushPreview {
		t.Helper()
		p, err := service.PreviewTagPush(ctx, "origin", "release/one")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	before := preview()
	if before.PushURL != bare || before.Hash == gitSelectionOutput(t, ours, "rev-parse", "HEAD") {
		t.Fatalf("tag preview did not select the annotated object and selected remote: %+v", before)
	}
	testgit.Must(t, ours, "tag", "--force", "--annotate", "release/one", "--message=Changed release")
	if err := service.PushTagReviewed(ctx, before); !errors.Is(err, ErrTagPushPreviewStale) {
		t.Fatalf("tag moved = %v", err)
	}
	before = preview()
	testgit.Must(t, ours, "config", "remote.origin.pushurl", origin)
	if err := service.PushTagReviewed(ctx, before); !errors.Is(err, ErrTagPushPreviewStale) {
		t.Fatalf("push destination moved = %v", err)
	}
	if err := testgit.Run(t, origin, "show-ref", "--tags"); err == nil {
		t.Fatal("stale preview wrote tags to the fetch remote")
	}
	if err := testgit.Run(t, bare, "show-ref"); err == nil {
		t.Fatal("preview or stale apply wrote to the push remote")
	}
	testgit.Must(t, ours, "config", "remote.origin.pushurl", bare)
	testgit.Must(t, ours, "config", "remote.origin.push", "+refs/heads/*:refs/heads/*")
	testgit.Must(t, ours, "config", "remote.origin.mirror", "true")
	if _, err := service.PreviewTagPush(ctx, "origin", "release/one"); err == nil {
		t.Fatal("preview accepted a mirror remote")
	}
	testgit.Must(t, ours, "config", "remote.origin.mirror", "false")
	testgit.Must(t, ours, "config", "push.followTags", "true")
	valid := preview()
	if err := service.PushTagReviewed(ctx, valid); err != nil {
		t.Fatal(err)
	}
	if got := gitSelectionOutput(t, bare, "show-ref"); got != valid.Hash+" refs/tags/release/one" {
		t.Fatalf("push wrote the wrong refs: %s", got)
	}
	testgit.Must(t, ours, "tag", "--force", "release/one", "HEAD")
	if err := service.PushTagReviewed(ctx, preview()); err == nil {
		t.Fatal("push replaced an existing remote tag")
	}
	if got := gitSelectionOutput(t, bare, "show-ref"); got != valid.Hash+" refs/tags/release/one" {
		t.Fatalf("rejected push changed the remote: %s", got)
	}
}

func TestGitPushPreviewRedactsExistingRemoteCredentials(t *testing.T) {
	_, ours, _ := remoteFixture(t)
	testgit.Must(t, ours, "config", "remote.origin.url", "https://someone:fetchsecret@example.test/fetch")
	testgit.Must(t, ours, "config", "remote.origin.pushurl", "https://someone:pushsecret@example.test/push")
	testgit.Must(t, ours, "tag", "release")
	service := New(ours)
	p, err := service.PreviewPushURL(t.Context(), "origin", "ssh://git@example.test/release")
	if err != nil || p.FetchURL != "https://example.test/fetch" || p.OldPushURL != "https://example.test/push" {
		t.Fatalf("URL review = %+v, %v", p, err)
	}
	tag, err := service.PreviewTagPush(t.Context(), "origin", "release")
	if err != nil || tag.PushURL != p.OldPushURL {
		t.Fatalf("tag review = %+v, %v", tag, err)
	}
	if _, err := service.PreviewPushURL(t.Context(), "origin", "https://someone:newsecret@example.test/release"); err == nil || strings.Contains(err.Error(), "newsecret") {
		t.Fatalf("new credentials were accepted or exposed: %v", err)
	}
	testgit.Must(t, ours, "config", "remote.origin.pushurl", "https://someone:rotated@example.test/push")
	if err := service.PushTagReviewed(t.Context(), tag); !errors.Is(err, ErrTagPushPreviewStale) {
		t.Fatalf("changed hidden URL = %v", err)
	}
}
