package main

import (
	_ "embed"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	webview "github.com/jchv/go-webview2"
)

//go:embed titlebar.js
var titlebar string

// guiBuild is set by -ldflags "-H=windowsgui -X main.guiBuild=1".
var guiBuild string

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	setWindowLongPtr = user32.NewProc("SetWindowLongPtrW")
	callWindowProc   = user32.NewProc("CallWindowProcW")
	setWindowPos     = user32.NewProc("SetWindowPos")
	showWindow       = user32.NewProc("ShowWindow")
	postMessage      = user32.NewProc("PostMessageW")
	releaseCapture   = user32.NewProc("ReleaseCapture")
	isZoomed         = user32.NewProc("IsZoomed")
	systemMetrics    = user32.NewProc("GetSystemMetrics")
	messageBox       = user32.NewProc("MessageBoxW")
	setDPIContext    = user32.NewProc("SetProcessDpiAwarenessContext")
	dpiForSystem     = user32.NewProc("GetDpiForSystem")
	attachConsole    = kernel32.NewProc("AttachConsole")

	previousProc uintptr
)

const (
	wmNCCalcSize    = 0x0083
	wmNCLButtonDown = 0x00A1
	wmClose         = 0x0010
	htCaption       = 2
	htTop           = 12
)

// The window must be created and pumped on one thread.
func init() { runtime.LockOSThread() }

// setupOutput gives a windowed build somewhere to print: the terminal it was
// started from, and a log file.
func setupOutput(dir string) {
	if guiBuild == "" {
		return
	}
	if ok, _, _ := attachConsole.Call(^uintptr(0)); ok != 0 {
		if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
			os.Stdout = f
		}
	}
	if err := os.MkdirAll(dir, 0o700); err == nil {
		if f, err := os.OpenFile(filepath.Join(dir, "deepgo.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			log.SetOutput(f)
		}
	}
}

// alert shows an error that a windowed build could not otherwise report.
func alert(text string) {
	if guiBuild == "" {
		return
	}
	t, _ := syscall.UTF16PtrFromString(text)
	title, _ := syscall.UTF16PtrFromString("DeepGo")
	messageBox.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(title)), 0x10)
}

type rect struct{ left, top, right, bottom int32 }

// frameless removes the title bar and keeps the resize borders, snapping and
// animations of a normal window.
func frameless(hwnd, msg, wp, lp uintptr) uintptr {
	if msg == wmNCCalcSize && wp != 0 {
		r := (*rect)(unsafe.Pointer(lp)) // first field of NCCALCSIZE_PARAMS
		top := r.top
		res, _, _ := callWindowProc.Call(previousProc, hwnd, msg, wp, lp)
		r.top = top
		if z, _, _ := isZoomed.Call(hwnd); z != 0 {
			// A maximized window hangs over the screen edge by its frame.
			frame, _, _ := systemMetrics.Call(33)  // SM_CYSIZEFRAME
			padded, _, _ := systemMetrics.Call(92) // SM_CXPADDEDBORDER
			r.top += int32(frame + padded)
		}
		return res
	}
	res, _, _ := callWindowProc.Call(previousProc, hwnd, msg, wp, lp)
	return res
}

// runWindow shows url in a borderless window and returns when it is closed. It
// reports false when the WebView2 runtime is not available.
func runWindow(url, dir string) bool {
	if setDPIContext.Find() == nil {
		setDPIContext.Call(^uintptr(3)) // per monitor, version 2
	}
	dpi := uintptr(96)
	if dpiForSystem.Find() == nil {
		dpi, _, _ = dpiForSystem.Call()
	}
	screenW, _, _ := systemMetrics.Call(0)
	screenH, _, _ := systemMetrics.Call(1)
	w := webview.NewWithOptions(webview.WebViewOptions{
		AutoFocus: true,
		DataPath:  filepath.Join(dir, "webview"),
		WindowOptions: webview.WindowOptions{Title: "DeepGo", IconId: 1, Center: true,
			Width:  uint(min(1280*dpi/96, screenW*9/10)),
			Height: uint(min(820*dpi/96, screenH*9/10))},
	})
	if w == nil {
		return false
	}
	hwnd := uintptr(w.Window())
	err := w.Bind("deepgoWindow", func(action string) {
		switch action {
		case "drag", "resizetop":
			hit := uintptr(htCaption)
			if action == "resizetop" {
				hit = htTop
			}
			releaseCapture.Call()
			postMessage.Call(hwnd, wmNCLButtonDown, hit, 0)
		case "minimize":
			showWindow.Call(hwnd, 6)
		case "maximize":
			if z, _, _ := isZoomed.Call(hwnd); z != 0 {
				showWindow.Call(hwnd, 9) // restore
			} else {
				showWindow.Call(hwnd, 3)
			}
		case "close":
			postMessage.Call(hwnd, wmClose, 0, 0)
		}
	})
	if err != nil {
		log.Print(err)
		return false
	}
	previousProc, _, _ = setWindowLongPtr.Call(hwnd, ^uintptr(3), syscall.NewCallback(frameless)) // GWLP_WNDPROC
	setWindowPos.Call(hwnd, 0, 0, 0, 0, 0, 0x27)                                                  // recalculate the frame
	w.Init(titlebar)
	w.Navigate(url)
	w.Run()
	return true
}
