//go:build windows

package termsvc

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	kernel32                              = syscall.NewLazyDLL("kernel32.dll")
	procCreatePseudoConsole               = kernel32.NewProc("CreatePseudoConsole")
	procResizePseudoConsole               = kernel32.NewProc("ResizePseudoConsole")
	procClosePseudoConsole                = kernel32.NewProc("ClosePseudoConsole")
	procInitializeProcThreadAttributeList = kernel32.NewProc("InitializeProcThreadAttributeList")
	procUpdateProcThreadAttribute         = kernel32.NewProc("UpdateProcThreadAttribute")
	procDeleteProcThreadAttributeList     = kernel32.NewProc("DeleteProcThreadAttributeList")
)

const (
	procThreadAttributePseudoConsole = 0x00020016
	extendedStartupInfoPresent       = 0x00080000
	createUnicodeEnvironment         = 0x00000400
)

type startupInfoEx struct {
	syscall.StartupInfo
	attributes uintptr
}

type ptyOptions struct {
	Path   string
	Args   []string
	Dir    string
	Env    []string
	Cols   int
	Rows   int
	Width  int
	Height int
}

var errPTYClosed = errors.New("pty: closed")

type ptyProc struct {
	mu      sync.Mutex
	console uintptr // HPCON, 0 once closed
	in      *os.File
	out     *os.File
	process syscall.Handle
	pid     int
	code    int
	waitErr error
	exited  chan struct{}
}

func startPTY(o ptyOptions) (*ptyProc, error) {
	if err := procCreatePseudoConsole.Find(); err != nil {
		return nil, errors.New("pty: ConPTY needs Windows 10 1809 or later")
	}
	if o.Cols <= 0 || o.Rows <= 0 {
		o.Cols, o.Rows = 80, 24
	}
	if len(o.Args) == 0 {
		o.Args = []string{o.Path}
	}

	var inR, inW, outR, outW syscall.Handle
	if err := syscall.CreatePipe(&inR, &inW, nil, 0); err != nil {
		return nil, fmt.Errorf("pty: %w", err)
	}
	if err := syscall.CreatePipe(&outR, &outW, nil, 0); err != nil {
		_ = syscall.CloseHandle(inR)
		_ = syscall.CloseHandle(inW)
		return nil, fmt.Errorf("pty: %w", err)
	}

	var console uintptr
	r, _, _ := procCreatePseudoConsole.Call(
		conPTYCoord(o.Cols, o.Rows),
		uintptr(inR),
		uintptr(outW),
		0,
		uintptr(unsafe.Pointer(&console)),
	)
	_ = syscall.CloseHandle(inR)
	_ = syscall.CloseHandle(outW)
	if r != 0 {
		_ = syscall.CloseHandle(inW)
		_ = syscall.CloseHandle(outR)
		return nil, fmt.Errorf("pty: CreatePseudoConsole: %w", syscall.Errno(r&0xFFFF))
	}

	p := &ptyProc{
		console: console,
		in:      os.NewFile(uintptr(inW), "conpty-in"),
		out:     os.NewFile(uintptr(outR), "conpty-out"),
		exited:  make(chan struct{}),
	}
	if err := p.spawn(o); err != nil {
		_ = p.Close()
		_ = p.out.Close()
		return nil, err
	}
	go func() {
		p.code, p.waitErr = p.waitProcess()
		close(p.exited)
	}()
	return p, nil
}

func (p *ptyProc) spawn(o ptyOptions) error {
	var size uintptr
	_, _, _ = procInitializeProcThreadAttributeList.Call(0, 1, 0, uintptr(unsafe.Pointer(&size)))
	list := make([]byte, size)
	if r, _, err := procInitializeProcThreadAttributeList.Call(uintptr(unsafe.Pointer(&list[0])), 1, 0, uintptr(unsafe.Pointer(&size))); r == 0 {
		return fmt.Errorf("pty: InitializeProcThreadAttributeList: %w", err)
	}
	defer procDeleteProcThreadAttributeList.Call(uintptr(unsafe.Pointer(&list[0])))
	if r, _, err := procUpdateProcThreadAttribute.Call(uintptr(unsafe.Pointer(&list[0])), 0, procThreadAttributePseudoConsole, p.console, unsafe.Sizeof(p.console), 0, 0); r == 0 {
		return fmt.Errorf("pty: UpdateProcThreadAttribute: %w", err)
	}

	si := startupInfoEx{attributes: uintptr(unsafe.Pointer(&list[0]))}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = syscall.STARTF_USESTDHANDLES
	si.StdInput = syscall.InvalidHandle
	si.StdOutput = syscall.InvalidHandle
	si.StdErr = syscall.InvalidHandle

	cmdline, err := syscall.UTF16PtrFromString(conPTYCommandLine(o.Path, o.Args))
	if err != nil {
		return err
	}
	var dir *uint16
	if o.Dir != "" {
		if dir, err = syscall.UTF16PtrFromString(o.Dir); err != nil {
			return err
		}
	}
	var env *uint16
	if len(o.Env) > 0 {
		block := conPTYEnvironmentBlock(o.Env)
		env = &block[0]
	}
	var pi syscall.ProcessInformation
	err = syscall.CreateProcess(
		nil,
		cmdline,
		nil,
		nil,
		false,
		extendedStartupInfoPresent|createUnicodeEnvironment,
		env,
		dir,
		&si.StartupInfo,
		&pi,
	)
	if err != nil {
		return fmt.Errorf("pty: starting %s: %w", o.Path, err)
	}
	_ = syscall.CloseHandle(pi.Thread)
	p.process = pi.Process
	p.pid = int(pi.ProcessId)
	return nil
}

func (p *ptyProc) waitProcess() (int, error) {
	if _, err := syscall.WaitForSingleObject(p.process, syscall.INFINITE); err != nil {
		return 0, err
	}
	var code uint32
	err := syscall.GetExitCodeProcess(p.process, &code)
	_ = syscall.CloseHandle(p.process)
	return int(code), err
}

func (p *ptyProc) Wait() (int, error) {
	<-p.exited
	return p.code, p.waitErr
}

func (p *ptyProc) Exited() <-chan struct{} { return p.exited }

func (p *ptyProc) Read(b []byte) (int, error) { return p.out.Read(b) }

func (p *ptyProc) Write(b []byte) (int, error) {
	n, err := p.in.Write(b)
	if errors.Is(err, os.ErrClosed) {
		err = errPTYClosed
	}
	return n, err
}

func (p *ptyProc) Resize(cols, rows, _, _ int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.console == 0 {
		return errPTYClosed
	}
	if r, _, _ := procResizePseudoConsole.Call(p.console, conPTYCoord(cols, rows)); r != 0 {
		return fmt.Errorf("pty: ResizePseudoConsole: %w", syscall.Errno(r&0xFFFF))
	}
	return nil
}

func (p *ptyProc) Pid() int { return p.pid }

func (p *ptyProc) Foreground() int { return 0 }

func (p *ptyProc) Close() error {
	p.mu.Lock()
	console := p.console
	p.console = 0
	p.mu.Unlock()
	if console == 0 {
		return nil
	}
	_ = p.in.Close()
	go func() {
		_, _, _ = procClosePseudoConsole.Call(console)
		_ = p.out.Close()
	}()
	return nil
}

func (p *ptyProc) Kill() error {
	if p.process == 0 {
		return nil
	}
	return syscall.TerminateProcess(p.process, 1)
}

func conPTYCoord(cols, rows int) uintptr {
	return uintptr(uint16(max(1, min(cols, 0x7FFF)))) | uintptr(uint16(max(1, min(rows, 0x7FFF))))<<16
}

func conPTYCommandLine(path string, args []string) string {
	parts := []string{syscall.EscapeArg(path)}
	if len(args) > 1 {
		for _, a := range args[1:] {
			parts = append(parts, syscall.EscapeArg(a))
		}
	}
	return strings.Join(parts, " ")
}

func conPTYEnvironmentBlock(env []string) []uint16 {
	var b []uint16
	for _, kv := range env {
		b = append(b, utf16.Encode([]rune(kv))...)
		b = append(b, 0)
	}
	if len(b) == 0 {
		b = append(b, 0)
	}
	return append(b, 0)
}
