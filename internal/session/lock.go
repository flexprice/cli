package session

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Variables so tests can shorten them.
var (
	// lockStale: a lock untouched for this long is presumed abandoned and is
	// broken. Its holder refreshes it every lockHeartbeat for as long as it
	// runs, so a renewal slowed by a keychain prompt or the server never looks
	// abandoned; only a holder that stopped running does.
	lockStale     = 30 * time.Second
	lockHeartbeat = 5 * time.Second
	// lockWait is longer than renewTimeout, so a waiter outlasts a renewal whose
	// slow part is the server.
	lockWait = 25 * time.Second
	lockPoll = 50 * time.Millisecond
)

// On Windows a file another process has open (a waiter reading a lock) can't
// be removed until it is closed, so removal is retried briefly.
const (
	removeTries = 5
	removeGap   = 20 * time.Millisecond
)

// DefaultLockDir is where renewal locks live: ~/.flexprice/locks.
func DefaultLockDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory: %w", err)
	}
	return filepath.Join(home, ".flexprice", "locks"), nil
}

// acquireLock takes <dir>/<profile>.lock, which serialises renewals across
// processes. Exclusive creation is the lock itself, which behaves the same on
// every OS without a dependency on flock or LockFileEx. The lock records pid,
// unix time and a nonce; release removes it only while it still holds the nonce.
// Its age is the time since it was last touched (see lockStale).
func acquireLock(ctx context.Context, dir, profile string) (release func(), err error) {
	if dir == "" {
		return nil, errors.New("session lock directory not set")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create the session lock directory: %w", err)
	}
	path := filepath.Join(dir, profile+".lock")
	nonce := rand.Text()
	deadline := time.Now().Add(lockWait)

	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			content := fmt.Sprintf("%d %d %s\n", os.Getpid(), time.Now().Unix(), nonce)
			_, werr := f.WriteString(content)
			if err := errors.Join(werr, f.Close()); err != nil {
				_ = removeFile(path)
				return nil, fmt.Errorf("write the session lock: %w", err)
			}
			stop := heartbeat(path, content)
			return func() {
				stop()
				releaseLock(path, content)
			}, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("take the session lock: %w", err)
		}

		if lockAge(path) > lockStale {
			retry, err := breakStaleLock(path)
			if err != nil {
				return nil, err
			}
			if retry {
				continue
			}
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("another flexprice command has been renewing this session for over %s; "+
				"try again, or delete %s if no other flexprice command is running", lockWait, path)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(lockPoll):
		}
	}
}

// breakStaleLock removes the lock if it is still stale once the guard is held,
// since another waiter may have broken it and taken a fresh one meanwhile.
// retry is false when the guard is busy, and the caller polls again.
func breakStaleLock(path string) (retry bool, err error) {
	unlock, ok := tryGuard(path)
	if !ok {
		return false, nil
	}
	defer unlock()
	if lockAge(path) <= lockStale {
		return true, nil
	}
	if err := removeFile(path); err != nil {
		return false, fmt.Errorf("remove the stale session lock: %w", err)
	}
	return true, nil
}

// releaseLock removes the lock only if it is still this holder's: a holder that
// outlived lockStale may find its lock broken and taken by another process.
// If the guard stays busy the lock is left to go stale.
func releaseLock(path, content string) {
	for range 50 {
		if unlock, ok := tryGuard(path); ok {
			if raw, err := os.ReadFile(path); err == nil && string(raw) == content {
				_ = removeFile(path)
			}
			unlock()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// tryGuard takes <lock>.break, held for every removal of a lock. Creation
// can't happen while the lock exists, so under the guard a lock checked as
// stale, or as one's own, can't be replaced before it is removed.
func tryGuard(lockPath string) (unlock func(), ok bool) {
	guard := lockPath + ".break"
	for range 2 {
		f, err := os.OpenFile(guard, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			return func() { _ = removeFile(guard) }, true
		}
		// The guard is held for microseconds, so an old one was left by a crash.
		// Breaking it is racy only if another crash-recovery runs at the same time.
		if !errors.Is(err, fs.ErrExist) || lockAge(guard) <= lockStale {
			return nil, false
		}
		_ = removeFile(guard)
	}
	return nil, false
}

func removeFile(path string) error {
	var err error
	for i := range removeTries {
		if i > 0 {
			time.Sleep(removeGap)
		}
		if err = os.Remove(path); err == nil || errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	}
	return err
}

// heartbeat refreshes the lock's modification time while the lock is still
// this holder's, until stop is called. A lock broken and taken by another
// process is left alone, so it can go stale if that process dies.
func heartbeat(path, content string) (stop func()) {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		tick := time.NewTicker(lockHeartbeat)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if raw, err := os.ReadFile(path); err != nil || string(raw) != content {
					return
				}
				now := time.Now()
				_ = os.Chtimes(path, now, now)
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(done) })
		<-finished
	}
}

// lockAge is the time since the lock was last touched: written by a new holder,
// or refreshed by a live holder's heartbeat.
func lockAge(path string) time.Duration {
	info, err := os.Stat(path)
	if err != nil {
		return 0 // gone: the next attempt creates it
	}
	return time.Since(info.ModTime())
}
