// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/sysproc_other.go

//go:build !linux

package main

import "syscall"

// attachAttrs starts a viewer's tmux client in its own session on the pty. Only Linux can kill the
// client when tether dies; elsewhere it exits on the hangup when its pty closes.
func attachAttrs() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true, Setctty: true}
}
