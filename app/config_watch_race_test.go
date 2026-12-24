package app

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"crude/types/setting"
)

// Hold an admitted callback across concurrent writes and watcher shutdown.
func TestWatchConfigConcurrentStopAndReload(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	cfgPath := ConfigPath()
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	fc := DefaultFileConfig()
	fc.Theme = &setting.Theme{Preset: "dark"}
	if err := SaveFileConfig(fc); err != nil {
		t.Fatal(err)
	}

	ch := make(chan FileConfig, 1)
	release := make(chan struct{})
	finished := make(chan struct{})
	var first sync.Once
	stop, err := watchFileConfig(func(msg FileConfig) {
		first.Do(func() {
			ch <- msg
			<-release
			close(finished)
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)

	// One deterministic valid write so strict load emits before concurrent churn.
	fc.Theme = &setting.Theme{Preset: "light"}
	if err := SaveFileConfig(fc); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-ch:
		if msg.Theme == nil || msg.Theme.Preset != "light" {
			t.Fatalf("reload returned theme %+v", msg.Theme)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial config reload")
	}

	var wg sync.WaitGroup
	const writers = 8
	for i := range writers {
		wg.Go(func() {
			cfg := LoadFileConfig()
			if cfg.Theme == nil {
				cfg.Theme = &setting.Theme{}
			}
			if i%2 == 0 {
				cfg.Theme.Preset = "light"
			} else {
				cfg.Theme.Preset = "high-contrast"
			}
			if err := SaveFileConfig(cfg); err != nil {
				t.Error(err)
			}
		})
	}

	var stopWG sync.WaitGroup
	for range 2 {
		stopWG.Go(func() {
			stop()
			select {
			case <-finished:
			default:
				t.Error("stop returned before the admitted reload finished")
			}
		})
	}
	wg.Wait()
	unblock()
	stopWG.Wait()
	cfg, err := loadFileConfigFrom(cfgPath)
	if err != nil || cfg.Theme == nil || cfg.Theme.Preset != "light" && cfg.Theme.Preset != "high-contrast" {
		t.Fatalf("last committed theme=%+v, err=%v", cfg.Theme, err)
	}
}
