//go:build windows

package state

import (
	"errors"
	"os"
)

// acquireFileLock uses exclusive creation as a writer lock. Windows is
// permanently excluded from this milestone, so cleanup there fails closed.
func acquireFileLock(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return file, nil
}

func releaseFileLock(file *os.File) {
	if file == nil {
		return
	}
	name := file.Name()
	file.Close()
	os.Remove(name)
}
