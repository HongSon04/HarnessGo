//go:build windows

package plugin

import (
	"context"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

const taskkillTimeout = 5 * time.Second

func setPluginProcAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
}

func killPluginTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return
	}
	pid := cmd.Process.Pid
	ctx, cancel := context.WithTimeout(context.Background(), taskkillTimeout)
	defer cancel()
	_ = exec.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
	_ = cmd.Process.Kill()
}
