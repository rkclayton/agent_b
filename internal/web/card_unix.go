//go:build !windows

package web

import "syscall"

func platformCard(*cardFacts) {}
func cardDisk(path string) uint64 {
	var v syscall.Statfs_t
	if syscall.Statfs(path, &v) != nil {
		return 0
	}
	return uint64(v.Bavail) * uint64(v.Bsize) >> 30 << 30
}
