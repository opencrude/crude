package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const codexSources = "https://raw.githubusercontent.com/openai/codex/main/codex-rs/"

// TestCodexRoleModelsAreCurrent compares the models Crude uses for background
// work on a ChatGPT account with the ones the current Codex sources use: the
// approval review model, and the newest Terra-class model in the Codex model
// list. It fails as soon as OpenAI changes either; then update the constants
// in codex_standard.go and the settings reference. It skips with -short or
// when GitHub cannot be reached, because it tests Codex, not the network.
func TestCodexRoleModelsAreCurrent(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: the Codex sources are read from GitHub")
	}
	providerSource, ok := fetchCodexSource(t, "model-provider/src/provider.rs")
	if !ok {
		return
	}
	review := regexp.MustCompile(`DEFAULT_APPROVAL_REVIEW_PREFERRED_MODEL: &str = "([^"]+)"`).FindStringSubmatch(providerSource)
	if review == nil {
		t.Fatal("the Codex sources no longer name DEFAULT_APPROVAL_REVIEW_PREFERRED_MODEL; find how Codex chooses its review model now")
	}
	if review[1] != CodexAutoReviewModel {
		t.Fatalf("Codex reviews actions with %q, Crude uses %q. Set CodexAutoReviewModel to %q.", review[1], CodexAutoReviewModel, review[1])
	}
	listSource, ok := fetchCodexSource(t, "models-manager/models.json")
	if !ok {
		return
	}
	type listedModel struct {
		Slug       string `json:"slug"`
		Visibility string `json:"visibility"`
	}
	var list struct {
		Models []listedModel `json:"models"`
	}
	if err := json.Unmarshal([]byte(listSource), &list); err != nil {
		t.Fatalf("the Codex model list is not JSON: %v", err)
	}
	if !slices.ContainsFunc(list.Models, func(m listedModel) bool { return m.Slug == CodexAutoReviewModel }) {
		t.Fatalf("the Codex model list no longer has %q", CodexAutoReviewModel)
	}
	newest := ""
	for _, m := range list.Models {
		if strings.HasSuffix(m.Slug, codexBackgroundFamily) && m.Visibility == "list" && (newest == "" || newerModel(m.Slug, newest)) {
			newest = m.Slug
		}
	}
	if newest != CodexBackgroundModel {
		t.Fatalf("the newest Terra-class Codex model is %q, Crude uses %q. Set CodexBackgroundModel to %q.", newest, CodexBackgroundModel, newest)
	}
}

func fetchCodexSource(t *testing.T, path string) (string, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, codexSources+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Skipf("GitHub is not reachable: %v", err)
		return "", false
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		if response.StatusCode == http.StatusNotFound {
			t.Fatalf("the Codex sources moved %s; find where Codex keeps it now", path)
		}
		t.Skipf("GitHub answered HTTP %d", response.StatusCode)
		return "", false
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		t.Skipf("GitHub did not send %s: %v", path, err)
		return "", false
	}
	return string(body), true
}

// newerModel compares the version numbers in two model IDs such as
// gpt-6.1-terra and gpt-5.6-terra.
func newerModel(a, b string) bool {
	version := func(id string) []int {
		var out []int
		for _, part := range regexp.MustCompile(`\d+`).FindAllString(id, -1) {
			n, _ := strconv.Atoi(part)
			out = append(out, n)
		}
		return out
	}
	return slices.Compare(version(a), version(b)) > 0
}

func TestNewerModelComparesVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"gpt-6.1-terra", "gpt-5.6-terra", true},
		{"gpt-6.10-terra", "gpt-6.9-terra", true},
		{"gpt-6-terra", "gpt-6.1-terra", false},
		{"gpt-6.1-terra", "gpt-6.1-terra", false},
	} {
		if got := newerModel(c.a, c.b); got != c.want {
			t.Errorf("newerModel(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
