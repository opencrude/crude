package safety

import (
	"sync"
	"testing"
)

// Agents check commands at the same time. A shared word expander once
// crashed the process when two checks ran together, so every check must use
// its own working state.
func TestConcurrentChecksShareNoWorkingState(t *testing.T) {
	lines := []string{
		`d=$(cat "$CRUDE_TEMP_DIR/path.txt"); cd "$d" && go test ./...`,
		`bash -c "echo \"$HOME\" && git -C \"$PWD\" status"`,
		`wsl -e bash -lc 'cd "$HOME/repo" && make test'`,
		`for f in "${files[@]}"; do echo "$f"; done`,
		`python - <<'PY'` + "\nprint(1)\nPY",
		`git commit -m "fix: ${BRANCH:-main} build"`,
	}
	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Go(func() {
			for i := range 400 {
				line := lines[(i+worker)%len(lines)]
				CheckCommandSafetyWithPolicy(line, nil, DefaultCommandPolicy())
			}
		})
	}
	wg.Wait()
}
