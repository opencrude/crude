package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"crude/internal/logger"
)

const memoryWatchEvery = 2 * time.Second

// watchMemory records in core.log that the computer runs out of memory and
// which process of Crude uses the most, while it still can: a process that the
// system stops writes nothing. It also records each process of this core that
// the system stopped for memory.
func watchMemory(ctx context.Context, lg *logger.ProcessLog) {
	tick := time.NewTicker(memoryWatchEvery)
	defer tick.Stop()
	watch := memoryWatch{proc: "/proc", group: ownGroup(), log: lg}
	watch.killed = watch.kills()
	for {
		watch.sample()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

type memoryWatch struct {
	proc   string
	group  string // folder of this core's control group, "" when unknown
	log    *logger.ProcessLog
	low    uint64 // available kB at the last line, 0 while there is enough
	killed uint64
}

func (w *memoryWatch) sample() {
	available, total := memoryAvailable(filepath.Join(w.proc, "meminfo"))
	if total == 0 {
		return
	}
	switch floor := min(total/12, 1<<20); {
	case available < floor && (w.low == 0 || available < w.low/2):
		w.low = max(available, 1)
		name, pid, size := w.largest()
		w.log.Warn("MEMORY", "low", "available_mb", available>>10, "total_mb", total>>10,
			"largest", name, "largest_pid", pid, "largest_mb", size>>20)
	case available > 2*floor && w.low != 0:
		w.low = 0
		w.log.Info("MEMORY", "recovered", "available_mb", available>>10)
	}
	if killed := w.kills(); killed > w.killed {
		w.killed = killed
		w.log.Warn("MEMORY", "process_stopped_by_system", "count", killed, "available_mb", available>>10)
	}
}

func memoryAvailable(path string) (available, total uint64) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, 0
	}
	for line := range strings.Lines(string(raw)) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		value, _ := strconv.ParseUint(fields[1], 10, 64)
		switch fields[0] {
		case "MemTotal:":
			total = value
		case "MemAvailable:":
			return value, total
		}
	}
	return 0, 0
}

// largest returns the process of this core's group with the most memory.
func (w *memoryWatch) largest() (name string, pid int, size uint64) {
	raw, _ := os.ReadFile(filepath.Join(w.group, "cgroup.procs"))
	for field := range strings.FieldsSeq(string(raw)) {
		statm, err := os.ReadFile(filepath.Join(w.proc, field, "statm"))
		if err != nil {
			continue
		}
		var virtual, resident uint64
		if _, err := fmt.Sscan(string(statm), &virtual, &resident); err != nil {
			continue
		}
		if resident *= uint64(os.Getpagesize()); resident > size {
			comm, _ := os.ReadFile(filepath.Join(w.proc, field, "comm"))
			name, size = strings.TrimSpace(string(comm)), resident
			pid, _ = strconv.Atoi(field)
		}
	}
	return name, pid, size
}

// kills is how many processes of the group the system stopped for memory.
func (w *memoryWatch) kills() uint64 {
	raw, _ := os.ReadFile(filepath.Join(w.group, "memory.events"))
	for line := range strings.Lines(string(raw)) {
		if value, ok := strings.CutPrefix(line, "oom_kill "); ok {
			count, _ := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
			return count
		}
	}
	return 0
}

func ownGroup() string {
	raw, _ := os.ReadFile("/proc/self/cgroup")
	for line := range strings.Lines(string(raw)) {
		if group, ok := strings.CutPrefix(strings.TrimSpace(line), "0::"); ok {
			return filepath.Join("/sys/fs/cgroup", group)
		}
	}
	return ""
}
