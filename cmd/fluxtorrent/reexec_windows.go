//go:build windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// CREATE_NEW_PROCESS_GROUP, from the Windows process creation flags.
const createNewProcessGroup = 0x00000200

// reExec starts a fresh copy of this binary and lets the current process exit:
// Windows has no syscall.Exec, so the image cannot be replaced in place.
//
// It is safe here because main shuts down first — the listener, the BitTorrent
// client (and its port) and the bbolt file lock are already released, so the
// child starts on a clean slate. A new process group keeps the child alive when
// the console window this process was started from is closed.
func reExec() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup}
	return cmd.Start()
}
