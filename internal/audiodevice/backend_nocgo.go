//go:build !cgo || js

package audiodevice

func platform(Mode) (Backend, error) { return nil, ErrUnavailable }
