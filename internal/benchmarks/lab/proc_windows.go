//go:build windows

package lab

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

func setDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func killDetached(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	_ = cmd.Process.Kill()
}

// runDetached runs a command in its own process group with a wall timeout.
func runDetached(argv []string, cwd string, env map[string]string, timeout int, _ string) error {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = envList(env)
	setDetached(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return runnerWaitError(err)
	case <-time.After(time.Duration(timeout) * time.Second):
		killDetached(cmd)
		<-done
		return errTimeout
	}
}

// runDetachedToFile runs a command with stdout+stderr redirected to a log file.
func runDetachedToFile(argv []string, cwd string, env map[string]string, timeout int, logPath string) error {
	f, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer f.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = envList(env)
	cmd.Stdout = f
	cmd.Stderr = f
	setDetached(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return runnerWaitError(err)
	case <-time.After(time.Duration(timeout) * time.Second):
		killDetached(cmd)
		<-done
		return errTimeout
	}
}
