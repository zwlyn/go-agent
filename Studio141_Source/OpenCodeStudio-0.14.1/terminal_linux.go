//go:build linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

type unixTerminal struct {
	master *os.File
	cmd    *exec.Cmd
	once   sync.Once
}

func ioctlPTY(fd uintptr, request uintptr, arg unsafe.Pointer) error {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(arg))
	if e != 0 {
		return e
	}
	return nil
}
func startTerminalProcess(dir, shell string, cols, rows int, command ...string) (terminalProcess, error) {
	if shell != "shell" && shell != "powershell" && shell != "cmd" {
		return nil, fmt.Errorf("无效 shell")
	}
	m, e := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	var n uint32
	var unlock int32
	if e = ioctlPTY(m.Fd(), 0x80045430, unsafe.Pointer(&n)); e == nil {
		e = ioctlPTY(m.Fd(), 0x40045431, unsafe.Pointer(&unlock))
	}
	if e != nil {
		m.Close()
		return nil, e
	}
	s, e := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if e != nil {
		m.Close()
		return nil, e
	}
	defer s.Close()
	cmd := exec.Command("/bin/sh", "-i")
	if len(command) > 0 && command[0] != "" {
		cmd = exec.Command("/bin/sh", "-c", command[0])
	}
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	cmd.Stdin = s
	cmd.Stdout = s
	cmd.Stderr = s
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	t := &unixTerminal{master: m, cmd: cmd}
	if e = t.Resize(cols, rows); e == nil {
		e = cmd.Start()
	}
	if e != nil {
		m.Close()
		return nil, e
	}
	return t, nil
}
func (t *unixTerminal) Read(b []byte) (int, error)  { return t.master.Read(b) }
func (t *unixTerminal) Write(b []byte) (int, error) { return t.master.Write(b) }
func (t *unixTerminal) Resize(c, r int) error {
	v := [4]uint16{uint16(r), uint16(c), 0, 0}
	return ioctlPTY(t.master.Fd(), 0x5414, unsafe.Pointer(&v))
}
func (t *unixTerminal) Stop() {
	t.once.Do(func() { _ = syscall.Kill(-t.cmd.Process.Pid, syscall.SIGKILL); _ = t.master.Close() })
}
func (t *unixTerminal) Wait() (int, error) {
	e := t.cmd.Wait()
	if t.cmd.ProcessState != nil {
		return t.cmd.ProcessState.ExitCode(), e
	}
	return -1, e
}
