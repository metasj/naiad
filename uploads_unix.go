//go:build linux || darwin

package main

import "syscall"

// statDiskSpace returns available (non-root) and total bytes on the filesystem containing dir.
func statDiskSpace(dir string) (avail, total uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	bsize := uint64(st.Bsize)
	return st.Bavail * bsize, st.Blocks * bsize, nil
}
