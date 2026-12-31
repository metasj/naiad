//go:build !no_guard

package main

import (
	"os"
	"syscall"
)

// limits are kept by the system, which ends the process at once.
func limits() error {
	os.WriteFile("/proc/self/oom_score_adj", []byte("1000"), 0) // if memory runs out all the same, this process goes first
	syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10)
	for what, most := range map[int]uint64{syscall.RLIMIT_CPU: layoutCPU, syscall.RLIMIT_DATA: layoutData, syscall.RLIMIT_CORE: 0} {
		if err := syscall.Setrlimit(what, &syscall.Rlimit{Cur: most, Max: most}); err != nil {
			return err
		}
	}
	return nil
}
