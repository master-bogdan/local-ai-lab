//go:build !windows

package state

import (
	"fmt"
	"os"
	"syscall"
)

// fileIdentity returns a platform file identity ("device:inode") for a regular
// file, or "" when the path is missing, not a regular file, or cannot be
// verified. Cleanup fails closed whenever the identity is uncertain.
func fileIdentity(path string) string {
	if path == "" {
		return ""
	}
	info, err := os.Lstat(path)
	if err != nil {
		return ""
	}
	if !info.Mode().IsRegular() {
		return ""
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino)
}
