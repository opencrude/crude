package commandrun

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// memoryYield is how much sooner than Crude its commands stop when the memory
// of the computer runs out, in thousandths of that memory. Chrome uses the same
// distance for its pages.
const memoryYield = 300

// yieldMemory tells the kernel to stop a command before Crude. The processes
// that the command starts inherit it. A process can always raise its own value
// and that of its children, so this needs no rights.
func yieldMemory(pid int) {
	own, err := os.ReadFile("/proc/self/oom_score_adj")
	if err != nil {
		return
	}
	value, err := strconv.Atoi(strings.TrimSpace(string(own)))
	if err != nil {
		return
	}
	path := filepath.Join("/proc", strconv.Itoa(pid), "oom_score_adj")
	_ = os.WriteFile(path, []byte(strconv.Itoa(min(1000, value+memoryYield))), 0)
}
