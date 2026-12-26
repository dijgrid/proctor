// Package lock lets processes take turns. The system frees a lock when its
// process ends, however that happens, so a crash cannot leave one behind.
package lock

import "os"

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

// Release lets another process have the lock.
func (l *Lock) Release() { l.f.Close() }
