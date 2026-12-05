package lspedit

import (
	"path/filepath"
	"testing"
)

func TestTargetPathAcceptsOnlyReviewableWorkspaceFiles(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "pkg", "main.go")
	outside := filepath.Join(filepath.Dir(root), "other.go")
	uri := func(path string) string {
		slashed := filepath.ToSlash(path)
		if slashed[0] != '/' {
			slashed = "/" + slashed
		}
		return "file://" + slashed
	}
	for name, test := range map[string]struct {
		raw  string
		want string
		ok   bool
	}{
		"inside":         {uri(inside), inside, true},
		"outside":        {uri(outside), "", false},
		"git data":       {uri(filepath.Join(root, ".GIT", "config")), "", false},
		"root itself":    {uri(root), "", false},
		"remote host":    {"file://example.com" + uri(inside)[len("file://"):], "", false},
		"not a file uri": {"https://example.com/a.go", "", false},
		"query":          {uri(inside) + "?x=1", "", false},
		"relative":       {"file:///relative.go", "", false},
	} {
		got, err := TargetPath(root, test.raw)
		if (err == nil) != test.ok || got != test.want {
			t.Errorf("%s: TargetPath = %q, %v; want %q ok=%v", name, got, err, test.want, test.ok)
		}
	}
}
