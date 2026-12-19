package httpx

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// limiter spaces request starts per origin, within this process and, through
// a reservation file under StateDir, across concurrent pill-legal processes.
//
// Cross-process protocol: take a short-lived lock file, read
// <origin>.json, reserve the next slot max(now, LastStart+interval,
// NotBefore) by writing it as LastStart, release the lock, then sleep until
// the slot. The lock is never held across the sleep or the HTTP request, so a
// killed process can only ever strand it for staleLock. A Retry-After seen on
// a response is merged into NotBefore under the same brief lock.
type limiter struct {
	dir      string
	interval time.Duration
	maxWait  time.Duration
	sleep    func(context.Context, time.Duration) error

	mu     sync.Mutex
	locks  map[string]*sync.Mutex
	memory map[string]limitState
}

type limitState struct {
	LastStart int64 `json:"last_start_unix_ms"`
	NotBefore int64 `json:"not_before_unix_ms"`
}

// staleLock is how old a lock file may get before another process removes
// it. The lock only guards a small JSON read/write, so this is short.
var staleLock = 10 * time.Second

// lockWait bounds how long acquiring the brief state lock may take.
var lockWait = 30 * time.Second

var safeOrigin = regexp.MustCompile(`^[a-z0-9.-]{1,253}$`)

func newLimiter(dir string, interval, maxWait time.Duration, sleep func(context.Context, time.Duration) error) *limiter {
	return &limiter{dir: dir, interval: interval, maxWait: maxWait, sleep: sleep,
		locks: map[string]*sync.Mutex{}, memory: map[string]limitState{}}
}

func (l *limiter) originMutex(origin string) *sync.Mutex {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.locks[origin]
	if m == nil {
		m = &sync.Mutex{}
		l.locks[origin] = m
	}
	return m
}

// acquire blocks until this origin may start a request. The returned release
// must be called once the response is fully read, with any Retry-After.
// Within one process the origin mutex keeps one request in flight.
func (l *limiter) acquire(ctx context.Context, origin string) (func(time.Duration), error) {
	if !safeOrigin.MatchString(origin) {
		return nil, &Error{Code: "policy", Message: "bad origin"}
	}
	m := l.originMutex(origin)
	m.Lock()
	slot, err := l.reserve(ctx, origin)
	if err != nil {
		m.Unlock()
		return nil, err
	}
	if err := l.sleep(ctx, time.Until(slot)); err != nil {
		m.Unlock()
		return nil, &Error{Code: "network", Message: "cancelled while waiting for rate limit"}
	}
	return func(retryAfter time.Duration) {
		if retryAfter > 0 {
			_ = l.update(ctx, origin, func(s *limitState) bool {
				nb := time.Now().Add(retryAfter).UnixMilli()
				if nb <= s.NotBefore {
					return false
				}
				s.NotBefore = nb
				return true
			})
		}
		m.Unlock()
	}, nil
}

// reserve claims the next start slot for origin and returns it.
func (l *limiter) reserve(ctx context.Context, origin string) (time.Time, error) {
	var slot time.Time
	var tooLong time.Duration
	err := l.update(ctx, origin, func(s *limitState) bool {
		now := time.Now()
		next := now
		if t := time.UnixMilli(s.LastStart).Add(l.interval); t.After(next) {
			next = t
		}
		if t := time.UnixMilli(s.NotBefore); t.After(next) {
			next = t
		}
		if w := next.Sub(now); w > l.maxWait {
			tooLong = w
			return false
		}
		// Persist whole milliseconds, rounded up, so no reader sees an
		// earlier start than the slot actually taken.
		ms := next.UnixMilli()
		if time.UnixMilli(ms).Before(next) {
			ms++
		}
		slot = time.UnixMilli(ms)
		s.LastStart = ms
		return true
	})
	if err != nil {
		return time.Time{}, err
	}
	if tooLong > 0 {
		return time.Time{}, &Error{Code: "rate_limited", RetryAfter: tooLong,
			Message: fmt.Sprintf("origin %s is cooling down for %s (honoring Retry-After)", origin, tooLong.Round(time.Second))}
	}
	return slot, nil
}

// update applies fn to the origin's state under the brief cross-process lock
// and persists it when fn reports a change.
func (l *limiter) update(ctx context.Context, origin string, fn func(*limitState) bool) error {
	unlock := func() {}
	if l.dir != "" {
		u, err := l.lockFile(ctx, origin)
		if err != nil {
			return err
		}
		unlock = u
	}
	defer unlock()
	st := l.load(origin)
	if fn(&st) {
		l.store(origin, st)
	}
	return nil
}

func (l *limiter) load(origin string) limitState {
	l.mu.Lock()
	st := l.memory[origin]
	l.mu.Unlock()
	if l.dir == "" {
		return st
	}
	b, err := os.ReadFile(filepath.Join(l.dir, origin+".json"))
	if err != nil {
		return st
	}
	var fs limitState
	if json.Unmarshal(b, &fs) == nil {
		if fs.LastStart > st.LastStart {
			st.LastStart = fs.LastStart
		}
		if fs.NotBefore > st.NotBefore {
			st.NotBefore = fs.NotBefore
		}
	}
	return st
}

func (l *limiter) store(origin string, st limitState) {
	l.mu.Lock()
	l.memory[origin] = st
	l.mu.Unlock()
	if l.dir == "" {
		return
	}
	b, _ := json.Marshal(st)
	p := filepath.Join(l.dir, origin+".json")
	tmp, err := os.CreateTemp(l.dir, ".rl-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(b)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		os.Remove(tmp.Name())
		return
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		os.Remove(tmp.Name())
	}
}

func lockToken() []byte {
	var n [8]byte
	_, _ = rand.Read(n[:])
	return []byte(fmt.Sprintf("%d:%s\n", os.Getpid(), hex.EncodeToString(n[:])))
}

// lockFile takes the brief cross-process lock using O_EXCL creation, which is
// portable across Linux, macOS and Windows without cgo. The file holds a
// unique pid:nonce token; unlock removes it only while it still holds ours.
func (l *limiter) lockFile(ctx context.Context, origin string) (func(), error) {
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return nil, &Error{Code: "policy", Message: fmt.Sprintf("cannot create rate-limit state dir %s (set XDG_CACHE_HOME to a writable directory): %v", l.dir, err)}
	}
	p := filepath.Join(l.dir, origin+".lock")
	token := lockToken()
	deadline := time.Now().Add(lockWait)
	for {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, werr := f.Write(token)
			cerr := f.Close()
			if werr != nil || cerr != nil {
				removeIfOwned(p, token)
				return nil, &Error{Code: "policy", Message: "cannot write rate-limit lock " + p}
			}
			return func() { removeIfOwned(p, token) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, &Error{Code: "policy", Message: fmt.Sprintf("cannot create rate-limit lock %s (set XDG_CACHE_HOME to a writable directory): %v", p, err)}
		}
		breakStale(p)
		if time.Now().After(deadline) {
			return nil, &Error{Code: "rate_limited", Message: "timed out waiting for another pill-legal process's rate-limit lock " + p}
		}
		if err := l.sleep(ctx, 50*time.Millisecond); err != nil {
			return nil, &Error{Code: "network", Message: "cancelled while waiting for rate-limit lock"}
		}
	}
}

// removeIfOwned unlinks the lock only if it still carries token, so a holder
// whose lock was broken as stale never deletes its successor's lock.
func removeIfOwned(p string, token []byte) {
	b, err := os.ReadFile(p)
	if err == nil && bytes.Equal(b, token) {
		os.Remove(p)
	}
}

// breakStale removes a lock older than staleLock, but only if its content is
// unchanged since it was judged stale (a fresh holder rewrites the file).
func breakStale(p string) {
	fi, err := os.Stat(p)
	if err != nil || time.Since(fi.ModTime()) <= staleLock {
		return
	}
	before, err := os.ReadFile(p)
	if err != nil {
		return
	}
	if fi2, err := os.Stat(p); err != nil || !fi2.ModTime().Equal(fi.ModTime()) {
		return
	}
	if now, err := os.ReadFile(p); err == nil && bytes.Equal(now, before) {
		os.Remove(p)
	}
}
