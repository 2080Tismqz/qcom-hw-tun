//go:build windows

package main

import (
	"net"
	"syscall"
)

const ipUnicastIF = 31 // Windows IPPROTO_IP IP_UNICAST_IF (expects 4-byte interface index in network byte order)

func htonl(v uint32) uint32 {
	return ((v & 0x000000ff) << 24) |
		((v & 0x0000ff00) << 8) |
		((v & 0x00ff0000) >> 8) |
		((v & 0xff000000) >> 24)
}

func findInterfaceByIP(ipStr string) *net.Interface {
	target := net.ParseIP(ipStr)
	if target == nil {
		return nil
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for i := range ifaces {
		addrs, err := ifaces[i].Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.Equal(target) {
				return &ifaces[i]
			}
		}
	}
	return nil
}

// bindDialerControl forces outbound IPv4 sockets out of the physical NIC owning outIP,
// completely bypassing 0.0.0.0/1 + 128.0.0.0/1 takeover routes on Windows.
func bindDialerControl(outIP string) func(network, address string, c syscall.RawConn) error {
	iface := findInterfaceByIP(outIP)
	if iface == nil {
		return nil
	}
	idxNetOrder := int(htonl(uint32(iface.Index)))
	return func(network, address string, c syscall.RawConn) error {
		var sockErr error
		if err := c.Control(func(fd uintptr) {
			sockErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.IPPROTO_IP, ipUnicastIF, idxNetOrder)
		}); err != nil {
			return err
		}
		return sockErr
	}
}
