//go:build windows

package api

import "golang.org/x/sys/windows"

// diskUsage returns total/free/used bytes for path, or ok=false when the
// volume cannot be queried (e.g. a POSIX-style path such as "/config").
func diskUsage(path string) (total, free, used int64, ok bool) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, 0, false
	}
	var freeToCaller, totalBytes, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &freeToCaller, &totalBytes, &totalFree); err != nil {
		return 0, 0, 0, false
	}
	total = int64(totalBytes)
	free = int64(freeToCaller)
	used = total - int64(totalFree)
	return total, free, used, true
}
