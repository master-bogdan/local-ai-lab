//go:build !windows

package state

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"syscall"
)

// An inode can be reused immediately after unlink. Include the file contents
// and modification time so cleanup and retry also detect edits and replacements.
// An empty identity never authorizes removal.
func fileIdentity(path string) string {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	// A concurrent replacement must not redirect this read or block on a FIFO.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return ""
	}
	stat, ok := opened.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	digest := sha256.New()
	n, err := io.Copy(digest, file)
	if err != nil || n != opened.Size() {
		return ""
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(opened, current) || current.Size() != n || !current.ModTime().Equal(opened.ModTime()) {
		return ""
	}
	return fmt.Sprintf("%d:%d:%d:%x", stat.Dev, stat.Ino, opened.ModTime().UnixNano(), digest.Sum(nil))
}
