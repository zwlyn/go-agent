//go:build windows && amd64

package main

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var ptyDLL = syscall.NewLazyDLL("kernel32.dll")
var createPC = ptyDLL.NewProc("CreatePseudoConsole")
var resizePC = ptyDLL.NewProc("ResizePseudoConsole")
var closePC = ptyDLL.NewProc("ClosePseudoConsole")
var initAttr = ptyDLL.NewProc("InitializeProcThreadAttributeList")
var updateAttr = ptyDLL.NewProc("UpdateProcThreadAttribute")
var deleteAttr = ptyDLL.NewProc("DeleteProcThreadAttributeList")
var resumeThread = ptyDLL.NewProc("ResumeThread")

type startupEx struct {
	syscall.StartupInfo
	Attributes uintptr
}
type winTerminal struct {
	in, out      *os.File
	process, job syscall.Handle
	pc           uintptr
	mu           sync.Mutex
	stopOnce     sync.Once
}

func coord(c, r int) uintptr { return uintptr(uint32(uint16(c)) | uint32(uint16(r))<<16) }
func startTerminalProcess(dir, shell string, cols, rows int, command ...string) (terminalProcess, error) {
	if e := createPC.Find(); e != nil {
		return nil, fmt.Errorf("需要 Windows 10 1809+ ConPTY: %w", e)
	}
	var exe string
	root := os.Getenv("SystemRoot")
	if root == "" {
		return nil, fmt.Errorf("SystemRoot missing")
	}
	switch shell {
	case "powershell":
		exe = filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	case "cmd":
		exe = filepath.Join(root, "System32", "cmd.exe")
	default:
		return nil, fmt.Errorf("无效 shell")
	}
	var inR, inW, outR, outW syscall.Handle
	if e := syscall.CreatePipe(&inR, &inW, nil, 0); e != nil {
		return nil, e
	}
	defer syscall.CloseHandle(inR)
	if e := syscall.CreatePipe(&outR, &outW, nil, 0); e != nil {
		syscall.CloseHandle(inW)
		return nil, e
	}
	defer syscall.CloseHandle(outW)
	t := &winTerminal{in: os.NewFile(uintptr(inW), "pty-in"), out: os.NewFile(uintptr(outR), "pty-out")}
	success := false
	defer func() {
		if !success {
			t.in.Close()
			t.out.Close()
			if t.pc != 0 {
				closePC.Call(t.pc)
			}
			if t.job != 0 {
				syscall.CloseHandle(t.job)
			}
		}
	}()
	hr, _, _ := createPC.Call(coord(cols, rows), uintptr(inR), uintptr(outW), 0, uintptr(unsafe.Pointer(&t.pc)))
	if int32(hr) < 0 {
		return nil, fmt.Errorf("CreatePseudoConsole HRESULT 0x%x", uint32(hr))
	}
	var size uintptr
	initAttr.Call(0, 1, 0, uintptr(unsafe.Pointer(&size)))
	if size == 0 || size > 1<<20 {
		return nil, fmt.Errorf("invalid attribute size")
	}
	attrs := make([]uintptr, (size+7)/8)
	a := uintptr(unsafe.Pointer(&attrs[0]))
	r, _, e := initAttr.Call(a, 1, 0, uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return nil, e
	}
	defer func() { deleteAttr.Call(a); runtime.KeepAlive(attrs) }()
	r, _, e = updateAttr.Call(a, 0, 0x00020016, t.pc, unsafe.Sizeof(t.pc), 0, 0)
	if r == 0 {
		return nil, e
	}
	job, _, e := createJob.Call(0, 0)
	if job == 0 {
		return nil, e
	}
	t.job = syscall.Handle(job)
	info := jobExtendedLimit{}
	info.Basic.Flags = 0x2000
	r, _, e = setJob.Call(job, 9, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if r == 0 {
		return nil, e
	}
	si := startupEx{Attributes: a}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi syscall.ProcessInformation
	// Start suspended, assign to the kill-on-close job before any child code runs.
	cmd := `"` + exe + `"`
	if shell == "powershell" {
		cmd += " -NoLogo -NoProfile"
		if len(command) > 0 && command[0] != "" {
			words := utf16.Encode([]rune(command[0]))
			buf := make([]byte, len(words)*2)
			for i, v := range words {
				binary.LittleEndian.PutUint16(buf[i*2:], v)
			}
			cmd += " -EncodedCommand " + base64.StdEncoding.EncodeToString(buf)
		}
	} else {
		cmd += " /D /Q"
		if len(command) > 0 && command[0] != "" {
			return nil, fmt.Errorf("Agent PTY requires PowerShell")
		}
	}
	cl, er := syscall.UTF16FromString(cmd)
	if er != nil {
		return nil, er
	}
	er = syscall.CreateProcess(p(exe), &cl[0], nil, nil, false, 0x00080000|0x00000004, nil, p(dir), &si.StartupInfo, &pi)
	if er != nil {
		return nil, er
	}
	defer syscall.CloseHandle(pi.Thread)
	r, _, e = assignJob.Call(job, uintptr(pi.Process))
	if r == 0 {
		syscall.TerminateProcess(pi.Process, 1)
		syscall.CloseHandle(pi.Process)
		return nil, e
	}
	r, _, e = resumeThread.Call(uintptr(pi.Thread))
	if uint32(r) == 0xffffffff {
		syscall.TerminateProcess(pi.Process, 1)
		syscall.CloseHandle(pi.Process)
		return nil, e
	}
	t.process = pi.Process
	success = true
	return t, nil
}
func (t *winTerminal) Read(b []byte) (int, error) {
	n, e := t.out.Read(b)
	if e != nil {
		t.out.Close()
	}
	return n, e
}
func (t *winTerminal) Write(b []byte) (int, error) { return t.in.Write(b) }
func (t *winTerminal) Resize(c, r int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pc == 0 {
		return fmt.Errorf("PTY closed")
	}
	hr, _, _ := resizePC.Call(t.pc, coord(c, r))
	if int32(hr) < 0 {
		return fmt.Errorf("ResizePseudoConsole HRESULT 0x%x", uint32(hr))
	}
	return nil
}
func (t *winTerminal) Stop() {
	t.stopOnce.Do(func() {
		t.mu.Lock()
		if t.job != 0 {
			syscall.CloseHandle(t.job)
			t.job = 0
		}
		t.mu.Unlock()
		// Closing a synchronous pipe can wait on a blocked writer. Close it
		// independently while the output drain remains active.
		go t.in.Close()
	})
}
func (t *winTerminal) Wait() (int, error) {
	_, e := syscall.WaitForSingleObject(t.process, syscall.INFINITE)
	var code uint32
	if e == nil {
		e = syscall.GetExitCodeProcess(t.process, &code)
	}
	syscall.CloseHandle(t.process)
	t.Stop()
	t.mu.Lock()
	pc := t.pc
	t.pc = 0
	t.mu.Unlock()
	if pc != 0 {
		closePC.Call(pc)
	}
	return int(code), e
}
