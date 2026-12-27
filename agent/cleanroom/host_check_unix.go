//go:build !windows

package cleanroom

import (
	"errors"
	"os"
	"runtime"
	"syscall"
)

// virtualizationAvailable checks, before any download, that this computer
// lets Crude use hardware virtualization.
func virtualizationAvailable() error {
	if runtime.GOOS != "linux" {
		return nil
	}
	file, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err == nil {
		return file.Close()
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("this computer has no KVM device (/dev/kvm). Turn on virtualization in the computer's firmware settings and load the kvm module. A cloud machine also needs nested virtualization")
	case errors.Is(err, os.ErrPermission), errors.Is(err, syscall.EACCES):
		return errors.New("your account cannot use /dev/kvm. Add it to the kvm group (sudo usermod -aG kvm $USER), then sign out and in again")
	}
	return err
}
