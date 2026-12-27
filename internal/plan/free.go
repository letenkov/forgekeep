//go:build darwin || linux

package plan

import "syscall"

func Free(dir string) *uint64 {
	var stat syscall.Statfs_t
	if syscall.Statfs(dir, &stat) != nil {
		return nil
	}
	n := uint64(stat.Bavail) * uint64(stat.Bsize)
	return &n
}
