//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

const (
	winDetachedProcess                = 0x00000008
	winProcessSynchronize             = 0x00100000
	winProcessQueryLimitedInformation = 0x1000
	winStillActive                    = 259
)

func setDaemonDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | winDetachedProcess,
		HideWindow:    true,
	}
}

func isDaemonProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(winProcessSynchronize|winProcessQueryLimitedInformation, false, uint32(pid))
	if err == nil {
		defer syscall.CloseHandle(h)
		ev, waitErr := syscall.WaitForSingleObject(h, 0)
		if waitErr == nil {
			return ev == syscall.WAIT_TIMEOUT
		}
		var code uint32
		if err := syscall.GetExitCodeProcess(h, &code); err == nil {
			return code == winStillActive
		}
		return false
	}
	h2, err2 := syscall.OpenProcess(winProcessQueryLimitedInformation, false, uint32(pid))
	if err2 != nil {
		return errors.Is(err2, syscall.ERROR_ACCESS_DENIED)
	}
	defer syscall.CloseHandle(h2)
	var code uint32
	if err := syscall.GetExitCodeProcess(h2, &code); err != nil {
		return false
	}
	return code == winStillActive
}

func terminateDaemonProcess(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid daemon pid %d", pid)
	}
	if !isDaemonProcessAlive(pid) {
		return nil
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	defer func() { _ = proc.Release() }()

	killErr := proc.Kill()
	if killErr != nil && !isDaemonProcessAlive(pid) {
		return nil
	}
	deadline := time.Now().Add(daemonStopTimeout)
	for time.Now().Before(deadline) {
		if !isDaemonProcessAlive(pid) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !isDaemonProcessAlive(pid) {
		return nil
	}
	if killErr != nil {
		return killErr
	}
	return fmt.Errorf("timed out waiting for daemon pid %d to exit", pid)
}
