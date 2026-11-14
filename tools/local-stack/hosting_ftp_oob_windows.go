//go:build windows

package main

import "syscall"

// soOOBInline is SO_OOBINLINE from winsock2.h; the syscall package does not
// export it on Windows.
const soOOBInline = 0x1001

// syscallFDFromUintptr converts the descriptor handed to Control() into the
// type syscall.SetsockoptInt expects on this platform.
func syscallFDFromUintptr(fd uintptr) syscall.Handle { return syscall.Handle(fd) }
