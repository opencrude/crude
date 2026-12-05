//go:build !windows && !linux && !darwin

package hostshell

import "runtime"

func invocationPlatform() string { return runtime.GOOS }

func invokingShell() string { return "" }
