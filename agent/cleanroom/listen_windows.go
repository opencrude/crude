package cleanroom

import (
	"net"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// listenRelay opens the host end of a room's model relay: a named pipe that
// only this user can open, and never from the network.
func listenRelay(_, room string) (net.Listener, string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, "", err
	}
	sid := user.User.Sid.String()
	address := `\\.\pipe\crude-clean-room-` + sid + "-" + room
	security := "D:P(D;;GA;;;NU)(A;;GA;;;" + sid + ")"
	listener, err := winio.ListenPipe(address, &winio.PipeConfig{SecurityDescriptor: security, InputBufferSize: 65536, OutputBufferSize: 65536})
	if err != nil {
		return nil, "", err
	}
	return listener, address, nil
}
