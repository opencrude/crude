package lsp

import (
	"errors"
	"os/exec"
	"sync"
)

// A browser starts no language servers.
type processTree struct {
	mu   sync.Mutex
	err  error
	done chan struct{}
}

func prepareProcess(*exec.Cmd) {}

func ownProcess(*exec.Cmd) (*processTree, error) { return nil, errors.ErrUnsupported }

func (t *processTree) stop() {}

func (t *processTree) wait() error { return errors.ErrUnsupported }
