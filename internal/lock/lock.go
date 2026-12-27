// Package lock lets processes take turns. The system frees a lock when its
// process ends, however that happens, so a crash cannot leave one behind.
package lock

import (
	"errors"
	"os"
	"time"
)

// Lock is a lock that this process holds.
type Lock struct{ f *os.File }

// Try takes the lock on a file, which it creates if needed. It returns nil if
// another process has it.
func Try(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	ok, err := tryLock(f)
	if err != nil || !ok {
		f.Close()
		return nil, err
	}
	return &Lock{f}, nil
}

// Wait takes a lock that nobody else keeps. Others may still have it for an
// instant, to see whether it is taken.
func Wait(path string, limit time.Duration) (*Lock, error) {
	for deadline := time.Now().Add(limit); ; time.Sleep(20 * time.Millisecond) {
		if l, err := Try(path); err != nil || l != nil {
			return l, err
		}
		if time.Now().After(deadline) {
			return nil, errors.New("another process holds " + path)
		}
	}
}

// Release lets another process have the lock.
func (l *Lock) Release() { l.f.Close() }
