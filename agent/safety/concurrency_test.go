package safety

import (
	"reflect"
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
	want := make([]*CommandSafetyResult, len(lines))
	for i, line := range lines {
		want[i] = CheckCommandSafetyWithPolicy(line, nil, DefaultCommandPolicy())
		if want[i] == nil || want[i].FullCommand != line || len(want[i].Calls) == 0 {
			t.Fatalf("no classification for command %d", i)
		}
	}
	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Go(func() {
			for i := range 400 {
				index := (i + worker) % len(lines)
				got := CheckCommandSafetyWithPolicy(lines[index], nil, DefaultCommandPolicy())
				if !reflect.DeepEqual(got, want[index]) {
					t.Errorf("worker %d got a different safety decision for command %d: %+v, want %+v", worker, index, got, want[index])
					return
				}
			}
		})
	}
	wg.Wait()
}
