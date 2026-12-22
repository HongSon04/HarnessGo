//go:build windows

package proposer

import (
	"os/exec"
	"strconv"
	"syscall"
)

// setProcAttrs puts the child in its own process group so a timeout can kill
// the whole tree.
func setProcAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// killTree kills the child and everything it spawned.
func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	kill := exec.Command("taskkill", "/T", "/F", "/PID", pid)
	_ = kill.Run()
	_ = cmd.Process.Kill()
}
