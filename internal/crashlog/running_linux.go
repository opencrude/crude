package crashlog

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// processRunning reports whether pid is the process that started at
// started. A reused PID whose process started at another time is not it.
func processRunning(pid int, started time.Time) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return !os.IsNotExist(err)
	}
	if started.IsZero() {
		return true
	}
	// Field 22 counts clock ticks since boot; the command name in field 2
	// can hold spaces, so count from its closing parenthesis.
	text := string(stat)
	end := strings.LastIndexByte(text, ')')
	if end < 0 {
		return true
	}
	fields := strings.Fields(text[end+1:])
	if len(fields) < 20 {
		return true
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return true
	}
	boot, ok := bootTime()
	if !ok {
		return true
	}
	// Linux reports these ticks in USER_HZ, which is 100 on every supported
	// architecture.
	start := boot.Add(time.Duration(ticks) * (time.Second / 100))
	return sameStart(start, started)
}

func bootTime() (time.Time, bool) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if value, ok := strings.CutPrefix(line, "btime "); ok {
			seconds, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil {
				return time.Time{}, false
			}
			return time.Unix(seconds, 0), true
		}
	}
	return time.Time{}, false
}
