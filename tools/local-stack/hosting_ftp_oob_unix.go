//go:build !windows

package main

import "syscall"

// soOOBInline is SO_OOBINLINE for this platform.
const soOOBInline = syscall.SO_OOBINLINE

// syscallFDFromUintptr converts the descriptor handed to Control() into the
// type syscall.SetsockoptInt expects on this platform.
func syscallFDFromUintptr(fd uintptr) int { return int(fd) }
