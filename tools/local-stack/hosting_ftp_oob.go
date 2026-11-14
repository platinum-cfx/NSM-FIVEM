package main

// FileZilla and other clients abort a transfer by sending the ABOR command as
// TCP urgent data (out-of-band), following RFC 959. Go's net package never
// enables SO_OOBINLINE, so those bytes are invisible to a normal read: the
// command is never seen, the server never answers, and the user's "cancel"
// hangs until the connection dies. Enabling SO_OOBINLINE makes urgent data
// arrive in the ordinary stream, which is exactly what the control loop reads.

import (
	"net"
	"syscall"
)

// enableOOBInline asks the kernel to deliver TCP urgent data inline.
func enableOOBInline(c net.Conn) {
	tc, ok := c.(*net.TCPConn)
	if !ok {
		return
	}
	rc, err := tc.SyscallConn()
	if err != nil {
		return
	}
	_ = rc.Control(func(fd uintptr) {
		_ = syscall.SetsockoptInt(syscallFDFromUintptr(fd), syscall.SOL_SOCKET, soOOBInline, 1)
	})
}
