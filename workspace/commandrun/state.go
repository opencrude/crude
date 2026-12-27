package commandrun

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"sync"
	"time"
)

type asyncCmdState struct {
	cmd              *exec.Cmd
	output           bytes.Buffer // append-only: snapshots may read a fixed prefix after unlocking
	store            *captureStore
	tempDir          string
	writeMu          sync.Mutex
	released         bool
	spill            *spill
	spilled          int
	captureErr       error
	text             captureText
	cancel           context.CancelFunc
	info             Info
	logs             *jobLogs
	done             chan struct{}
	abandon          chan struct{} // closed when a stop is not confirmed in time; nil for a task
	stopWait         time.Duration
	overdue          *time.Timer
	cleanup          func()
	mu               sync.Mutex
	outputMu         sync.Mutex
	outputChanged    chan struct{} // closed once on the next output/status/removal change
	input            io.WriteCloser
	interactionLease chan struct{}
	outputCursor     int
	readCursor       int
	// noticeBytes is the output the owner already received in full with its
	// settle notice. It is not a read cursor; read_async_output never moves it.
	noticeBytes    int
	tree           *ownedCommandTree
	settleObserver func(Info)
	settleQueued   bool // under Manager.mu: promotion and process exit can race
	settleClaimed  bool // under mu: reported inline or claimed for publication
	processSettled bool
}
