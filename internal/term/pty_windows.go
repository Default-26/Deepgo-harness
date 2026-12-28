package term

import (
	"os"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// conPTY is a shell behind a Windows pseudo console (Windows 10 1809 or newer).
type conPTY struct {
	in, out *os.File
	mu      sync.Mutex
	console windows.Handle
	proc    windows.Handle
	exited  bool
}

func startPTY(path string, args []string, dir string, env []string, cols, rows int) (process, error) {
	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
		return nil, err
	}
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		windows.CloseHandle(inR)
		windows.CloseHandle(inW)
		return nil, err
	}
	p := &conPTY{in: os.NewFile(uintptr(inW), "conpty-in"), out: os.NewFile(uintptr(outR), "conpty-out")}
	fail := func(err error) (process, error) {
		if p.console != 0 {
			windows.ClosePseudoConsole(p.console)
		}
		p.in.Close()
		p.out.Close()
		return nil, err
	}
	err := windows.CreatePseudoConsole(windows.Coord{X: int16(cols), Y: int16(rows)}, inR, outW, 0, &p.console)
	windows.CloseHandle(inR) // the console holds its own copies
	windows.CloseHandle(outW)
	if err != nil {
		return fail(err)
	}
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return fail(err)
	}
	defer attrs.Delete()
	// This attribute takes the console handle itself, not a pointer to it.
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&p.console)), unsafe.Sizeof(p.console)); err != nil {
		return fail(err)
	}
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES // and give none: use the console
	si.ProcThreadAttributeList = attrs.List()

	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{path}, args...)))
	if err != nil {
		return fail(err)
	}
	cwd, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return fail(err)
	}
	block := utf16.Encode([]rune(strings.Join(env, "\x00") + "\x00\x00"))
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, line, nil, nil, false,
		windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT, &block[0], cwd, &si.StartupInfo, &pi); err != nil {
		return fail(err)
	}
	windows.CloseHandle(pi.Thread)
	p.proc = pi.Process
	return p, nil
}

func (p *conPTY) Read(b []byte) (int, error)  { return p.out.Read(b) }
func (p *conPTY) Write(b []byte) (int, error) { return p.in.Write(b) }

func (p *conPTY) Resize(cols, rows int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.console == 0 {
		return nil
	}
	return windows.ResizePseudoConsole(p.console, windows.Coord{X: int16(cols), Y: int16(rows)})
}

func (p *conPTY) closeConsole() {
	p.mu.Lock()
	c := p.console
	p.console = 0
	p.mu.Unlock()
	if c != 0 {
		windows.ClosePseudoConsole(c) // ends the output pipe
	}
}

func (p *conPTY) Wait() int {
	windows.WaitForSingleObject(p.proc, windows.INFINITE)
	var code uint32
	windows.GetExitCodeProcess(p.proc, &code)
	p.mu.Lock()
	p.exited = true
	windows.CloseHandle(p.proc)
	p.mu.Unlock()
	p.closeConsole()
	p.in.Close()
	return int(code)
}

func (p *conPTY) Kill() {
	p.mu.Lock()
	if !p.exited {
		windows.TerminateProcess(p.proc, 1)
	}
	p.mu.Unlock()
	p.closeConsole()
}
