//go:build !darwin && !linux

package plan

func Free(dir string) *uint64 { return nil }
