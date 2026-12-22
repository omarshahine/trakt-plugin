package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

var errSyncLocked = errors.New("another sync is already running")

func acquireSyncLock() (*os.File, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	// Sync uses a single Trakt login per home directory, even when runs use
	// different sync configs. Keep the lock file so all runs lock the same file.
	file, err := os.OpenFile(filepath.Join(home, ".trakt-sync.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open sync lock: %w", err)
	}
	if err := lockSyncFile(file); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("acquire sync lock: %w", err)
	}
	return file, nil
}
