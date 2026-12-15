package desktop

import (
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFinderWorkflowAcceptsFilesAndFolders(t *testing.T) {
	command := "exec " + quoteShell(`/Users/O'Neil & Co/bin/crude`) + ` --desktop-open "$@"`
	for file, body := range map[string]string{
		"Info.plist":     serviceInfo,
		"document.wflow": fmt.Sprintf(serviceWorkflow, html.EscapeString(command)),
	} {
		path := filepath.Join(t.TempDir(), file)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("/usr/bin/plutil", "-lint", path).CombinedOutput(); err != nil {
			t.Fatalf("Finder cannot read %s: %v %s", file, err, out)
		}
	}
}
