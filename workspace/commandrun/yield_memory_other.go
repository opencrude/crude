//go:build unix && !linux

package commandrun

func yieldMemory(int) {}
