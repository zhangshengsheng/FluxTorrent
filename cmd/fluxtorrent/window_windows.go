//go:build windows

package main

import (
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
)

// desktopMode reports whether to show the UI in its own window instead of only
// serving HTTP. FT_NO_WINDOW=1 keeps the headless server, which is what a
// service, a container or a remote box wants.
func desktopMode() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("FT_NO_WINDOW"))) {
	case "1", "true", "yes", "on":
		return false
	}
	return true
}

// serveWindow shows the UI in a WebView2 window and blocks until it is closed.
//
// The WebView2 runtime ships with Windows 10/11 and the binding embeds the
// loader DLL, so nothing has to sit next to the binary. If a window still
// cannot be created the error lets main fall back to the plain server.
func serveWindow(url string) error {
	// The window is created on one thread and that same thread must pump its
	// messages; without pinning, the goroutine could migrate and never see them.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// WebView2 keeps its profile on disk; the default (next to the exe) fails on
	// a read-only install directory, so point it at a per-user folder.
	dataPath := ""
	if dir, err := os.UserCacheDir(); err == nil {
		if p := filepath.Join(dir, "FluxTorrent", "webview"); os.MkdirAll(p, 0o755) == nil {
			dataPath = p
		}
	}

	w := webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath:  dataPath,
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title:  "FluxTorrent",
			Width:  1280,
			Height: 800,
			Center: true,
		},
	})
	if w == nil {
		return errors.New("webview2: window could not be created (is the WebView2 runtime installed?)")
	}
	defer w.Destroy()

	w.Navigate(url)
	w.Run()
	return nil
}

// redirectLogs mirrors the log into <dir>/fluxtorrent.log so a build without a
// console still leaves something to diagnose.
func redirectLogs(dir string) {
	f, err := os.OpenFile(filepath.Join(dir, "fluxtorrent.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return // stderr is all we have
	}
	log.SetOutput(io.MultiWriter(os.Stderr, f))
}

// notifyFatal makes a startup failure visible in a build that has no console:
// without this, a port conflict looks like the exe simply refused to start.
func notifyFatal(msg string) {
	box := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")
	text, err := syscall.UTF16PtrFromString(msg)
	if err != nil {
		return
	}
	title, err := syscall.UTF16PtrFromString("FluxTorrent")
	if err != nil {
		return
	}
	// MB_OK | MB_ICONERROR | MB_SETFOREGROUND
	const flags = 0x00010010
	_, _, _ = box.Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), flags)
}
