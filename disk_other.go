//go:build !linux

package main

// diskSpace is only known on Linux, which is where the server runs.
func diskSpace(string) (free, total uint64, ok bool) { return 0, 0, false }
