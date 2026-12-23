//go:build !linux || (!amd64 && !arm64)

package main

// Cache dropping is only implemented on Linux; other platforms fall back to
// the OS cache state so the benchmark still compiles and runs.
func realBenchDropCache(path string, offset, length int64) error { return nil }

func realBenchSync() {}
