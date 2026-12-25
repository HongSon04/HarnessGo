//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

func setDaemonDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
}

func isDaemonProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func terminateDaemonProcess(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid daemon pid %d", pid)
	}
	if !isDaemonProcessAlive(pid) {
		return nil
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}

	graceDeadline := time.Now().Add(daemonGracefulStopTimeout)
	for time.Now().Before(graceDeadline) {
		if !isDaemonProcessAlive(pid) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}

	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	killDeadline := time.Now().Add(daemonForceStopTimeout)
	for time.Now().Before(killDeadline) {
		if !isDaemonProcessAlive(pid) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !isDaemonProcessAlive(pid) {
		return nil
	}
	return fmt.Errorf("timed out waiting for daemon pid %d to exit", pid)
}
