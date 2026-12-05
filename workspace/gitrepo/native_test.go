package gitrepo

import (
	"fmt"
	"os"
	"testing"

	"crude/internal/testhome"
)

func TestMain(m *testing.M) {
	// Native Git for Windows commonly ships with core.autocrlf=true in its
	// system config. Fixtures that assert exact bytes must choose their own
	// checkout policy instead of inheriting the developer's install settings.
	for name, value := range map[string]string{
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_ATTR_NOSYSTEM":   "1",
	} {
		if err := os.Setenv(name, value); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	os.Exit(testhome.Run(m))
}
