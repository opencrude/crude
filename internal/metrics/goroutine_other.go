//go:build !js

package metrics

import (
	"runtime"
	"strconv"
)

func goroutineID() uint64 {
	var buf [40]byte
	n := runtime.Stack(buf[:], false)
	// "goroutine 123 [running]:..."
	const prefix = len("goroutine ")
	if n <= prefix {
		return 0
	}
	end := prefix
	for end < n && buf[end] >= '0' && buf[end] <= '9' {
		end++
	}
	id, _ := strconv.ParseUint(string(buf[prefix:end]), 10, 64)
	return id
}
