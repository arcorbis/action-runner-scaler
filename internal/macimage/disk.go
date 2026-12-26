package macimage

import (
	"fmt"
	"syscall"
)

// FreeBytes returns the free bytes of the volume that holds path, for a user without privileges.
func FreeBytes(path string) (uint64, error) {
	var volume syscall.Statfs_t
	if err := syscall.Statfs(path, &volume); err != nil {
		return 0, fmt.Errorf("read the free disk: %w", err)
	}
	return volume.Bavail * uint64(volume.Bsize), nil
}
