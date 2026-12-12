package kernelruntime

import (
	"os"
	"runtime"
	"testing"

	"crude/internal/testhome"
)

// realJupyterRoots are the Jupyter data folders of the developer's real
// environment. testhome replaces HOME, so integration tests pass these as
// search paths to find installed kernels while kernels write to the test home.
var realJupyterRoots []string

func TestMain(m *testing.M) {
	realJupyterRoots = jupyterRoots(runtime.GOOS, newEnvironment(os.Environ(), runtime.GOOS), nil)
	os.Exit(testhome.Run(m))
}
