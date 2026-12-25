package network

import (
	"net"

	"golang.org/x/sys/windows"
)

func platformAdapter(iface net.Interface) adapterKind {
	row := windows.MibIfRow2{InterfaceIndex: uint32(iface.Index)}
	if windows.GetIfEntry2Ex(0, &row) != nil {
		return unknownAdapter
	}
	switch row.Type {
	case windows.IF_TYPE_PPP, windows.IF_TYPE_TUNNEL, 53: // IANA propVirtual, also used by IP tunnel drivers
		return tunnelAdapter
	case windows.IF_TYPE_IEEE80211, windows.IF_TYPE_ETHERNET_CSMACD:
		const hardwareInterface = 1 // MIB_IF_ROW2.InterfaceAndOperStatusFlags
		if row.InterfaceAndOperStatusFlags&hardwareInterface != 0 {
			return physicalAdapter
		}
		return virtualAdapter
	}
	return unknownAdapter
}
