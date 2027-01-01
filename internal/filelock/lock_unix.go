//go:build !windows

// Package filelock provides exclusive advisory locks released on close or process exit.
package filelock

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// Try takes an exclusive advisory lock on f without waiting and reports whether it got it.
func Try(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("flock: %w", err)
	}
	return true, nil
}

// Unlock frees f's lock.
func Unlock(f *os.File) error {
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		return fmt.Errorf("unlock: %w", err)
	}
	return nil
}
