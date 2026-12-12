//go:build !windows

package api

import "syscall"

// diskUsage returns total/free/used bytes for path, or ok=false when the
// filesystem cannot be stat'ed (e.g. the path does not exist yet).
func diskUsage(path string) (total, free, used int64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, 0, false
	}
	bsize := int64(st.Bsize)
	total = int64(st.Blocks) * bsize
	free = int64(st.Bavail) * bsize      // available to unprivileged users
	used = total - int64(st.Bfree)*bsize // reserved-aware used
	return total, free, used, true
}
