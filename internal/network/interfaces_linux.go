package network

import (
	"net"
	"os"
	"path/filepath"
)

func platformAdapter(iface net.Interface) adapterKind {
	path := filepath.Join("/sys/class/net", iface.Name)
	if _, err := os.Stat(filepath.Join(path, "device")); err == nil {
		return physicalAdapter
	}
	if _, err := os.Stat(filepath.Join(path, "tun_flags")); err == nil {
		return tunnelAdapter
	}
	if _, err := os.Stat(filepath.Join("/sys/devices/virtual/net", iface.Name)); err == nil {
		return virtualAdapter
	}
	return unknownAdapter
}
