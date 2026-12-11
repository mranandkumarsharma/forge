//go:build darwin

package network

import "golang.org/x/sys/unix"

func readKernel() (tcp, udp []byte, err error) {
	if tcp, err = unix.SysctlRaw("net.inet.tcp.pcblist_n"); err != nil {
		return nil, nil, err
	}
	if udp, err = unix.SysctlRaw("net.inet.udp.pcblist_n"); err != nil {
		return nil, nil, err
	}
	return tcp, udp, nil
}
