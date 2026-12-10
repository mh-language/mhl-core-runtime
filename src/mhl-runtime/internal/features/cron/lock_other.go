//go:build !unix

package cron

import "errors"

// ErrLocked is returned by TryLock when another process holds the lock.
var ErrLocked = errors.New("locked by another process")

// Lock is unsupported off Unix: mhl cron refuses to run there.
type Lock struct{}

// TryLock is unsupported off Unix.
func TryLock(path string) (*Lock, error) { return nil, ErrUnsupported }

// Unlock does nothing off Unix.
func (l *Lock) Unlock() error { return nil }

// Held is always false off Unix.
func Held(path string) bool { return false }
