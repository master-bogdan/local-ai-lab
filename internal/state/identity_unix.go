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
	return fileIdentityFromInfo(info)
}

// fileIdentityFromInfo returns the platform file identity ("device:inode") of
// a regular file's stat info, or "" when the info does not describe a regular
// file. Cleanup and journal reconciliation fail closed on an empty identity.
func fileIdentityFromInfo(info os.FileInfo) string {
	if info == nil || !info.Mode().IsRegular() {
		return ""
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino)
}
