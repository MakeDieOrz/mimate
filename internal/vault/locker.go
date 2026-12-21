package vault

import "sync"

// AccountLocker provides per-account mutual exclusion so concurrent requests
// never trigger overlapping STS token renewals that could kick each other out.
type AccountLocker struct {
	mu    sync.Mutex
	locks map[int64]*sync.Mutex
}

// NewAccountLocker returns a ready-to-use AccountLocker.
func NewAccountLocker() *AccountLocker {
	return &AccountLocker{
		locks: make(map[int64]*sync.Mutex),
	}
}

// WithLock acquires the exclusive lock for accountID and executes fn.
func (l *AccountLocker) WithLock(accountID int64, fn func() error) error {
	m := l.lockFor(accountID)
	m.Lock()
	defer m.Unlock()
	return fn()
}

func (l *AccountLocker) lockFor(accountID int64) *sync.Mutex {
	l.mu.Lock()
	defer l.mu.Unlock()
	m, ok := l.locks[accountID]
	if !ok {
		m = &sync.Mutex{}
		l.locks[accountID] = m
	}
	return m
}
