package syncx

import (
	"context"
	"sync"
)

// ContextRWLock is a reader-writer lock whose shared-lock waiters give up when
// their context ends. The zero value is ready to use.
type ContextRWLock struct {
	mu      sync.Mutex
	readers int
	writing bool
	// ready is closed whenever an exclusive writer releases the lock so waiting
	// readers wake up without polling.
	ready chan struct{}
}

// RLock acquires a shared lock, blocking only while an exclusive writer holds
// the lock, or returns ctx.Err() if ctx ends first.
func (l *ContextRWLock) RLock(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for {
		l.mu.Lock()
		if !l.writing {
			l.readers++
			l.mu.Unlock()
			return nil
		}
		wait := l.ready
		l.mu.Unlock()

		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// RUnlock releases a shared lock. It panics if no shared lock is held.
func (l *ContextRWLock) RUnlock() {
	l.mu.Lock()
	if l.readers <= 0 {
		l.mu.Unlock()
		panic("syncx: RUnlock of unlocked ContextRWLock")
	}
	l.readers--
	l.mu.Unlock()
}

// TryLock acquires the exclusive lock only if no readers and no writer hold it.
func (l *ContextRWLock) TryLock() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.writing || l.readers > 0 {
		return false
	}
	l.writing = true
	l.ready = make(chan struct{})
	return true
}

// Unlock releases the exclusive lock and wakes all waiting readers.
// It panics if the exclusive lock is not held.
func (l *ContextRWLock) Unlock() {
	l.mu.Lock()
	if !l.writing {
		l.mu.Unlock()
		panic("syncx: Unlock of unlocked ContextRWLock")
	}
	l.writing = false
	close(l.ready)
	l.ready = nil
	l.mu.Unlock()
}
