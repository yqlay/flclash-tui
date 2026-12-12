//go:build linux && !cgo && cli

package main

import (
	"encoding/binary"
	"net/netip"
	"time"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"
)

// Query one loopback listener, without opening a forwarded SSH channel or
// enumerating processes. A socket cookie changes even on immediate port reuse.
// Zero means the kernel could not confirm the listener (e.g. restricted WSL
// or container). The caller must then use the SOCKS handshake.
func cliSSHListenerCookie(address string) uint64 {
	endpoint, err := netip.ParseAddrPort(address)
	if err != nil || !endpoint.Addr().IsLoopback() || endpoint.Port() == 0 {
		return 0
	}
	conn, err := netlink.Dial(unix.NETLINK_SOCK_DIAG, nil)
	if err != nil {
		return 0
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		return 0
	}

	// linux/inet_diag.h: inet_diag_req_v2 with an exact local address,
	// wildcard peer and INET_DIAG_NOCOOKIE. No NLM_F_DUMP.
	const tcpListen = 10
	req := make([]byte, 56)
	req[0], req[1] = unix.AF_INET, unix.IPPROTO_TCP
	if endpoint.Addr().Is6() {
		req[0] = unix.AF_INET6
	}
	binary.NativeEndian.PutUint32(req[4:8], 1<<tcpListen)
	binary.BigEndian.PutUint16(req[8:10], endpoint.Port())
	copy(req[12:28], endpoint.Addr().AsSlice())
	binary.NativeEndian.PutUint64(req[48:56], ^uint64(0))
	messages, err := conn.Execute(netlink.Message{
		Header: netlink.Header{Type: unix.SOCK_DIAG_BY_FAMILY, Flags: netlink.Request},
		Data:   req,
	})
	if err != nil || len(messages) != 1 || messages[0].Header.Type != unix.SOCK_DIAG_BY_FAMILY {
		return 0
	}
	// inet_diag_msg has a four-byte header followed by inet_diag_sockid.
	reply := messages[0].Data
	if len(reply) < 72 || reply[0] != req[0] || reply[1] != tcpListen ||
		binary.BigEndian.Uint16(reply[4:6]) != endpoint.Port() {
		return 0
	}
	return binary.NativeEndian.Uint64(reply[44:52])
}
