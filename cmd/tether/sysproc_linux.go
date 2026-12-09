// tether - Developed by acidvegas in Go (https://github.com/acidvegas)
// cmd/tether/sysproc_linux.go

package main

import "syscall"

// attachAttrs starts a viewer's tmux client in its own session on the pty, killed if tether dies so
// no orphaned client stays attached.
func attachAttrs() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true, Setctty: true, Pdeathsig: syscall.SIGKILL}
}
