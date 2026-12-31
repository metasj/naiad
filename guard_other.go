//go:build !linux && !no_guard

package main

import (
	"os"
	"runtime/metrics"
	"time"
)

// limits are kept by the process itself on a Mac and on Windows: it looks at its time and memory again and again.
func limits() error {
	end := time.Now().Add(2 * layoutCPU * time.Second)
	s := []metrics.Sample{{Name: "/memory/classes/total:bytes"}}
	go func() {
		for ; time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			metrics.Read(s)
			if s[0].Value.Kind() == metrics.KindUint64 && s[0].Value.Uint64() >= layoutData {
				break
			}
		}
		os.Exit(1)
	}()
	return nil
}
