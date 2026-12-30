//go:build !linux && !darwin

package main

// statDiskSpace is a no-op stub on other systems, so there only the limits for each file and account hold.
func statDiskSpace(string) (avail, total uint64, err error) {
	return 0, 0, nil
}
