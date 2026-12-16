//go:build !windows

package main

// desktopMode is false outside Windows: those builds are servers, and a window
// would need a desktop session that a container does not have.
func desktopMode() bool { return false }

// serveWindow is never reached where desktopMode is false.
func serveWindow(url string) error { return nil }

// redirectLogs has nothing to do without a window: stderr is the log.
func redirectLogs(dir string) {}

// notifyFatal has nothing to add without a window: the console shows the log.
func notifyFatal(msg string) {}
