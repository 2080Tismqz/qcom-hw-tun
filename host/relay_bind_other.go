//go:build !windows

package main

import (
	"net"
	"syscall"
)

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

func bindDialerControl(outIP string) func(network, address string, c syscall.RawConn) error {
	iface := findInterfaceByIP(outIP)
	if iface == nil {
		return nil
	}
	ifName := iface.Name
	return func(network, address string, c syscall.RawConn) error {
		var sockErr error
		if err := c.Control(func(fd uintptr) {
			sockErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, ifName)
		}); err != nil {
			return err
		}
		return sockErr
	}
}
