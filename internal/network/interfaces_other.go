//go:build !linux && !windows

package network

import "net"

func platformAdapter(net.Interface) adapterKind { return unknownAdapter }
