package capability

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	captypes "crude/types/capability"
)

func TestCatalogDetailsKeepSourceMeasuresSeparate(t *testing.T) {
	svc, settings, _ := capabilityFixture(t)
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"servers":[{"server":{"name":"io.example/docs","description":"Search **documents**","repository":{"url":"https://github.com/example/docs"},"icons":[{"src":"https://unrelated.test/track"},{"src":"data:image/png;base64,AAAA"}],"remotes":[{"type":"streamable-http","url":"https://example.test/mcp"}]},"_meta":{"io.modelcontextprotocol.registry/official":{"updatedAt":"2026-03-04T20:20:00Z"}}}]}`)
	}))
	defer registry.Close()
	settings.Sources = map[string]captypes.SourceConfig{
		"private": {ID: "private", Kind: "registry", Location: registry.URL, Trusted: true},
	}
	if err := svc.Configure(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	entries, err := svc.Discover(t.Context(), "docs", captypes.KindMCP, 10)
	if err != nil || len(entries) != 1 || entries[0].Updated != "2026-03-04" || entries[0].Popularity != 0 || !strings.HasPrefix(entries[0].Picture, "data:image/") {
		t.Fatalf("registry metadata = %+v, %v", entries, err)
	}
	entry := entries[0]
	if _, err := svc.DiscoveryDetails(t.Context(), entry.ID); err == nil {
		t.Fatal("sent a private catalog result to a public service")
	}
	preview, err := svc.PreviewAcquisition(t.Context(), entry.ID, captypes.ScopeApplication, "install")
	if err != nil {
		t.Fatal(err)
	}
	details, err := repositoryDetails(t.Context(), Candidate{Entry: entry}, "example/docs", func(_ context.Context, address, _ string, _ int64) ([]byte, error) {
		switch address {
		case "https://api.github.com/repos/example/docs":
			return []byte(`{"stargazers_count":129,"owner":{"id":35}}`), nil
		case "https://api.github.com/repos/example/docs/readme":
			return []byte("## Setup\n\nRead [the guide](https://example.test/guide)."), nil
		}
		t.Errorf("unexpected request %q", address)
		return nil, errors.New("unexpected request")
	})
	if err != nil || details.Stars != 129 || details.Picture != entry.Picture || details.Popularity != 0 || !strings.Contains(details.Document, "## Setup") {
		t.Fatalf("repository detail = %+v, %v", details, err)
	}
	again, err := svc.PreviewAcquisition(t.Context(), entry.ID, captypes.ScopeApplication, "install")
	if err != nil || again.Token != preview.Token || again.Candidate.Document != "" {
		t.Fatalf("detail changed the acquisition: %+v, %v", again, err)
	}
}

func TestPublicSkillDetailUsesDirectoryPageNotAnInferredFolder(t *testing.T) {
	entry := captypes.Entry{Kind: captypes.KindSkill, Source: captypes.SkillsDirectorySourceID, Popularity: 5142}
	result, err := repositoryDetails(t.Context(), Candidate{Entry: entry, SkillID: "fast-tests"}, "team/tools", func(_ context.Context, address, _ string, limit int64) ([]byte, error) {
		if limit <= 0 || limit > 1<<20 {
			t.Errorf("unbounded metadata: %d", limit)
		}
		switch address {
		case "https://www.skills.sh/team/tools/fast-tests":
			return []byte(`<h1>fast-tests</h1><div class="prose"><p><strong>Run tests quickly.</strong></p><ul><li>Fast setup</li></ul></div><div class="prose"><h2>Usage</h2><p>Use <code>test</code>.</p></div><script>hidden</script>`), nil
		case "https://api.github.com/repos/team/tools":
			return []byte(`{"stargazers_count":523,"owner":{"id":42,"avatar_url":"http://local.invalid/"}}`), nil
		case "https://avatars.githubusercontent.com/u/42?s=96":
			return []byte("\x89PNG\r\n\x1a\n"), nil
		}
		t.Errorf("unexpected request %q", address)
		return nil, errors.New("unexpected request")
	})
	if err != nil || result.Stars != 523 || result.Popularity != 5142 || result.Description != "Run tests quickly." ||
		!strings.Contains(result.Document, "## Usage") || !strings.Contains(result.Document, "`test`") ||
		strings.Contains(result.Document, "hidden") || !strings.HasPrefix(result.Picture, "data:image/png;base64,") {
		t.Fatalf("skill detail = %+v, %v", result, err)
	}
}

func TestCatalogMetadataDestinationsAndCancellation(t *testing.T) {
	for _, invalid := range []string{"http://github.com/team/tool", "https://github.com/team/..", "https://github.com/team/repo/subtree", "https://github.com/user@host/repo", "https://github.com/team/repo?q=secret", "https://github.com/team/%2e%2e"} {
		if publicRepository(invalid) != "" {
			t.Errorf("accepted %q", invalid)
		}
	}
	if publicRepository("https://github.com/team/repo.git") != "team/repo" {
		t.Fatal("lost the public repository")
	}
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Error("followed a catalog redirect")
		}
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer redirect.Close()
	if _, err := fetchCatalogFile(t.Context(), redirect.URL, "application/json", 100); err == nil {
		t.Fatal("accepted a redirect")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := repositoryDetails(ctx, Candidate{}, "team/repo", fetchCatalogFile); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
