package app

import (
	"errors"
	"net"
	"os"
	"strconv"
	"syscall"

	"crude/internal/network"
	"crude/types/usertext"
)

// The Windows socket errors have no portable names in package syscall.
const (
	windowsAccess    = syscall.Errno(10013)
	windowsInUse     = syscall.Errno(10048)
	windowsNoAddress = syscall.Errno(10049)
)

func portInUse(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, windowsInUse)
}

// listenRefusal names the port or the address that the system refused.
func listenRefusal(address string, err error) error {
	host, port, _ := net.SplitHostPort(address)
	reason := "Crude cannot listen at " + address + ". Choose another address in Reachable from."
	switch {
	case portInUse(err):
		reason = "Port " + port + " is in use by another program. Stop that program, or enter an address with another port in Reachable from."
	case errors.Is(err, syscall.EADDRNOTAVAIL), errors.Is(err, windowsNoAddress):
		reason = "This computer does not have the address " + host + " now. Choose another one in Reachable from."
	case errors.Is(err, os.ErrPermission), errors.Is(err, windowsAccess):
		reason = "The system does not let Crude use port " + port + ". Enter an address with another port in Reachable from."
	}
	return usertext.Explain(reason, err)
}

// freePorts is how many ports after the usual one Crude tries.
const freePorts = 20

// prepareFreePort is Prepare for a change that the person makes. If another
// program holds the port that Crude itself chose, the change takes the next
// free one, and settings then hold that port: a paired device returns to the
// same address. Crude never moves a port that a person entered or that a proxy
// leads to.
func (h *coreRemote) prepareFreePort(settings *network.Settings) (*remoteListenerChange, error) {
	change, err := h.Prepare(*settings)
	usual := network.ListenPort(network.DefaultSettings().RemoteListenAddress)
	if !portInUse(err) || settings.RemotePublicURL != "" || network.ListenPort(settings.RemoteListenAddress) != usual {
		return change, err
	}
	first, convErr := strconv.Atoi(usual)
	if convErr != nil {
		return nil, err
	}
	for port := first + 1; port <= first+freePorts; port++ {
		next := *settings
		next.RemoteListenAddress = network.WithListenPort(settings.RemoteListenAddress, strconv.Itoa(port))
		change, nextErr := h.Prepare(next)
		if nextErr == nil {
			*settings = next
			return change, nil
		}
		if !portInUse(nextErr) {
			return nil, nextErr
		}
	}
	return nil, err
}
