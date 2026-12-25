package core

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"testing"

	"crude/core/coreprotocol"
	"crude/types/usertext"
	"crude/workspace/docsave"
)

func TestResourceDiskFullPreservesCause(t *testing.T) {
	codes := []syscall.Errno{syscall.ENOSPC}
	if runtime.GOOS == "windows" {
		codes = []syscall.Errno{39, 112}
	}
	for _, code := range codes {
		cause := fmt.Errorf("atomic write: %w", &os.PathError{Op: "write", Path: "stage", Err: code})
		fault := &coreprotocol.Fault{Code: resourceFaultCode(cause), Message: cause.Error()}
		if fault.Code != "disk_full" || usertext.Reason(fault) != "The disk is full. Free some space." {
			t.Errorf("save fault %v: %q", fault, usertext.Reason(fault))
		}
		if resourceFaultCode(errors.Join(docsave.ErrUncertain, cause)) != "outcome_uncertain" {
			t.Error("a disk error must not turn an unknown outcome into a refusal")
		}
		if resourceFaultCode(errors.New(cause.Error())) != "resource_failed" {
			t.Error("inferred a disk failure from diagnostic text")
		}
	}
}
