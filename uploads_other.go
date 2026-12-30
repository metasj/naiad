//go:build !unix

package main

// statDiskSpace is a no-op stub on non-Unix platforms.
func statDiskSpace(string) (avail, total uint64, err error) {
	return 0, 0, nil
}
