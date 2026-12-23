package main

import "syscall"

// diskSpace returns the space left for us and the total, for the disk holding dir.
func diskSpace(dir string) (free, total uint64, ok bool) {
	var s syscall.Statfs_t
	if syscall.Statfs(dir, &s) != nil {
		return 0, 0, false
	}
	return s.Bavail * uint64(s.Bsize), s.Blocks * uint64(s.Bsize), true
}
