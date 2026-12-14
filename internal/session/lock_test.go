package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func shortLockWait(t *testing.T, d time.Duration) {
	t.Helper()
	old := lockWait
	lockWait = d
	t.Cleanup(func() { lockWait = old })
}

func TestLock_CreatesPrivateDirAndRemovesOnRelease(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "locks")
	release, err := acquireLock(context.Background(), dir, "us")
	if err != nil {
		t.Fatalf("acquireLock: %v", err)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Errorf("lock dir mode = %v, want 0700", info.Mode().Perm())
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "us.lock"))
	if err != nil {
		t.Fatalf("lock file: %v", err)
	}
	fields := strings.Fields(string(raw))
	if len(fields) != 3 || fields[0] != strconv.Itoa(os.Getpid()) || fields[2] == "" {
		t.Errorf("lock file = %q, want pid, unix time and nonce", raw)
	}
	if ts, err := strconv.ParseInt(fields[1], 10, 64); err != nil || time.Since(time.Unix(ts, 0)) > time.Minute {
		t.Errorf("lock file time = %q, want the current unix time", fields[1])
	}

	release()
	if _, err := os.Stat(filepath.Join(dir, "us.lock")); !os.IsNotExist(err) {
		t.Errorf("lock file still present after release: %v", err)
	}
}

func TestLock_WaitsForTheHolder(t *testing.T) {
	dir := t.TempDir()
	release, err := acquireLock(context.Background(), dir, "us")
	if err != nil {
		t.Fatal(err)
	}

	got := make(chan error, 1)
	go func() {
		r, err := acquireLock(context.Background(), dir, "us")
		if err == nil {
			r()
		}
		got <- err
	}()

	select {
	case err := <-got:
		t.Fatalf("second acquire returned while the lock was held: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	release()
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("second acquire: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second acquire did not get the lock after release")
	}
}

func TestLock_OtherProfilesDoNotWait(t *testing.T) {
	dir := t.TempDir()
	shortLockWait(t, 100*time.Millisecond)
	release, err := acquireLock(context.Background(), dir, "us")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	r, err := acquireLock(context.Background(), dir, "in")
	if err != nil {
		t.Fatalf("lock for another profile: %v", err)
	}
	r()
}

func TestLock_BreaksAStaleLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "us.lock")
	old := time.Now().Add(-31 * time.Second)
	if err := os.WriteFile(path, fmt.Appendf(nil, "999999 %d\n", old.Unix()), 0o600); err != nil {
		t.Fatal(err)
	}
	// A holder that died stopped touching its lock.
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	release, err := acquireLock(context.Background(), dir, "us")
	if err != nil {
		t.Fatalf("acquireLock: %v", err)
	}
	defer release()
	if time.Since(start) > time.Second {
		t.Errorf("breaking a stale lock took %v", time.Since(start))
	}
	raw, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(raw), strconv.Itoa(os.Getpid())+" ") {
		t.Errorf("lock file = %q, want it rewritten by this process", raw)
	}
}

func TestLock_AgeIsTheTimeSinceTheLastTouch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "us.lock")

	// An empty lock is one whose owner hasn't written it yet: held, not stale.
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	shortLockWait(t, 150*time.Millisecond)
	if _, err := acquireLock(context.Background(), dir, "us"); err == nil {
		t.Fatal("a fresh empty lock was broken")
	}

	old := time.Now().Add(-31 * time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	release, err := acquireLock(context.Background(), dir, "us")
	if err != nil {
		t.Fatalf("an old empty lock was not broken: %v", err)
	}
	release()
}

func TestLock_GivesUpAfterABoundedWait(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "us.lock")
	if err := os.WriteFile(path, fmt.Appendf(nil, "999999 %d\n", time.Now().Unix()), 0o600); err != nil {
		t.Fatal(err)
	}
	shortLockWait(t, 200*time.Millisecond)

	start := time.Now()
	_, err := acquireLock(context.Background(), dir, "us")
	if err == nil {
		t.Fatal("want an error while another process holds the lock")
	}
	if elapsed := time.Since(start); elapsed < 200*time.Millisecond || elapsed > 2*time.Second {
		t.Errorf("gave up after %v, want about 200ms", elapsed)
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error = %q, want it to name the lock file", err)
	}
	if _, statErr := os.Stat(path); statErr != nil {
		t.Errorf("a fresh lock held by another process was removed: %v", statErr)
	}
}

func TestLock_StopsWaitingWhenTheContextEnds(t *testing.T) {
	dir := t.TempDir()
	release, err := acquireLock(context.Background(), dir, "us")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = acquireLock(ctx, dir, "us")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acquireLock = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("stopped after %v, want about 100ms", elapsed)
	}
}

func TestLock_ReleaseLeavesALockItNoLongerOwns(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "us.lock")
	release, err := acquireLock(context.Background(), dir, "us")
	if err != nil {
		t.Fatal(err)
	}

	// Broken as stale and taken by another process while this one still ran.
	other := fmt.Appendf(nil, "999999 %d othernonce\n", time.Now().Unix())
	if err := os.WriteFile(path, other, 0o600); err != nil {
		t.Fatal(err)
	}
	release()

	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != string(other) {
		t.Errorf("lock file = %q, %v; want the other process's lock untouched", raw, err)
	}
}

// Every waiter sees the same stale lock and tries to break it; at no moment may
// two of them hold the lock.
func TestLock_BreakingAStaleLockAdmitsOneHolderAtATime(t *testing.T) {
	shortLockWait(t, 2*time.Second)
	oldPoll := lockPoll
	lockPoll = time.Millisecond
	t.Cleanup(func() { lockPoll = oldPoll })

	const waiters, rounds = 8, 100
	overlaps := 0
	for range rounds {
		dir := t.TempDir()
		old := time.Now().Add(-31 * time.Second)
		stale := fmt.Appendf(nil, "999999 %d stalenonce\n", old.Unix())
		if err := os.WriteFile(filepath.Join(dir, "us.lock"), stale, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(dir, "us.lock"), old, old); err != nil {
			t.Fatal(err)
		}

		var holders, most atomic.Int32
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range waiters {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				release, err := acquireLock(context.Background(), dir, "us")
				if err != nil {
					t.Errorf("acquireLock: %v", err)
					return
				}
				n := holders.Add(1)
				for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
				}
				time.Sleep(time.Millisecond)
				holders.Add(-1)
				release()
			}()
		}
		close(start)
		wg.Wait()
		if most.Load() > 1 {
			overlaps++
		}
	}
	if overlaps > 0 {
		t.Errorf("%d of %d rounds had more than one holder at once", overlaps, rounds)
	}
}

func shortLockTimes(t *testing.T, stale, beat time.Duration) {
	t.Helper()
	oldStale, oldBeat := lockStale, lockHeartbeat
	lockStale, lockHeartbeat = stale, beat
	t.Cleanup(func() { lockStale, lockHeartbeat = oldStale, oldBeat })
}

// A renewal held up by a keychain prompt or a slow server outlives the stale
// age; while its command runs, no other command may take its lock.
func TestLock_HeartbeatKeepsASlowHolderAlive(t *testing.T) {
	shortLockTimes(t, 200*time.Millisecond, 20*time.Millisecond)
	dir := t.TempDir()
	path := filepath.Join(dir, "us.lock")
	release, err := acquireLock(context.Background(), dir, "us")
	if err != nil {
		t.Fatal(err)
	}
	mine, _ := os.ReadFile(path)

	shortLockWait(t, 600*time.Millisecond)
	if r, err := acquireLock(context.Background(), dir, "us"); err == nil {
		r()
		t.Fatal("a live holder's lock was broken after the stale age")
	}
	if raw, _ := os.ReadFile(path); string(raw) != string(mine) {
		t.Fatalf("lock file = %q, want the holder's %q", raw, mine)
	}

	release()
	r, err := acquireLock(context.Background(), dir, "us")
	if err != nil {
		t.Fatalf("lock not free after release: %v", err)
	}
	r()
}

// A holder whose lock was broken and taken by another process must not keep
// that other lock fresh.
func TestLock_HeartbeatTouchesOnlyItsOwnLock(t *testing.T) {
	shortLockTimes(t, 200*time.Millisecond, 10*time.Millisecond)
	dir := t.TempDir()
	path := filepath.Join(dir, "us.lock")
	release, err := acquireLock(context.Background(), dir, "us")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	old := time.Now().Add(-time.Minute)
	if err := os.WriteFile(path, []byte("999999 1 othernonce\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().After(old.Add(time.Second)) {
		t.Errorf("another process's lock was touched: modified %v", info.ModTime())
	}
}
