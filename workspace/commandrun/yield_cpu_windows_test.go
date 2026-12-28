package commandrun

import "golang.org/x/sys/windows"

func ownPriority() int {
	class, err := windows.GetPriorityClass(windows.CurrentProcess())
	if err != nil {
		return -1
	}
	return int(class)
}

func yieldedPriority() int {
	if ownPriority() == windows.IDLE_PRIORITY_CLASS {
		return windows.IDLE_PRIORITY_CLASS
	}
	return windows.BELOW_NORMAL_PRIORITY_CLASS
}
