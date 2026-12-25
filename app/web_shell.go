package app

import (
	"context"
	"errors"
	"os"

	"crude/app/webshell"
)

// A web shell is the shell that the core hosts for one paired browser
// device. The core starts it as its own process: its standard input and
// output carry a terminal stream (internal/termstream) instead of a console,
// and it connects to the core as a local session narrowed to that device.
// So the browser gets the whole Crude shell, while it runs only a small link
// client and a terminal.

// webShellHost is the browser terminal and notifier of a web shell.
type webShellHost struct {
	*webshell.Host
	device string
	resume bool // open the workspace that was used last
}

// webShellTerm is the terminal type of the browser terminal: Ghostty's
// terminal core, built for the web.
const webShellTerm = "xterm-ghostty"

// validWebShellDevice accepts a device ID as remotelink makes it: base64url.
func validWebShellDevice(device string) bool {
	if device == "" || len(device) > 64 {
		return false
	}
	for _, r := range device {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

// webShellProfile is the private composer profile of a device's shell. One
// shell per device runs at a time, so the profile lock never conflicts.
func webShellProfile(device string) string { return "web-" + device }

// RunWebShell runs the web shell for one device on standard input and
// output. The first frame is the viewer's size. The shell quits when its
// input ends: the core closes it when the device is gone for good.
func RunWebShell(home, device string, resume bool) error {
	if !validWebShellDevice(device) {
		return errors.New("a web shell needs a valid device ID")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	host, err := webshell.Open(ctx, os.Stdin, os.Stdout, os.Environ())
	if err != nil {
		return err
	}
	go func() {
		_ = host.Pump()
		cancel()
	}()
	root, err := os.UserHomeDir()
	if err != nil {
		root = home
	}
	flags := CLIFlags{webShell: &webShellHost{Host: host, device: device, resume: resume}}
	var next coreRestartExit
	err = runConnectedShellAttachment(home, root, "", webShellProfile(device), flags, &next)
	if endErr := host.End(err); err == nil {
		err = endErr
	}
	return err
}
