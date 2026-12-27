//go:build !darwin && !linux

package vault

import "os"

func lock(path string) (func(), error) {
	if err := os.Mkdir(path+".dir", 0700); err != nil {
		return nil, err
	}
	return func() { os.Remove(path + ".dir") }, nil
}
