package usecase

import (
	"sync"
	"time"
)

const (
	attemptWindow      = 10 * time.Minute
	attemptMaxFailures = 10
)

// attemptLimiter slows down password guessing: after too many failures
// within a window, a key is blocked until the window ends.
type attemptLimiter struct {
	mu       sync.Mutex
	failures map[string]*failureWindow
}

type failureWindow struct {
	count   int
	resetAt time.Time
}

func (l *attemptLimiter) blocked(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.failures[key]
	if w == nil {
		return false
	}
	if !now.Before(w.resetAt) {
		delete(l.failures, key)
		return false
	}
	return w.count >= attemptMaxFailures
}

func (l *attemptLimiter) fail(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failures == nil {
		l.failures = map[string]*failureWindow{}
	}
	w := l.failures[key]
	if w == nil || !now.Before(w.resetAt) {
		w = &failureWindow{resetAt: now.Add(attemptWindow)}
		l.failures[key] = w
	}
	w.count++
}

func (l *attemptLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, key)
}
