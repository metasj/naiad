//go:build !linux

package main

import (
	"os"
	"runtime"
	"time"
)

// limits are kept by the process itself on a Mac and on Windows: it looks at its time and memory again and again.
func limits() error {
	end := time.Now().Add(2 * layoutCPU * time.Second)
	go func() {
		for m := (runtime.MemStats{}); m.Sys < layoutData && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			runtime.ReadMemStats(&m)
		}
		os.Exit(1)
	}()
	return nil
}
