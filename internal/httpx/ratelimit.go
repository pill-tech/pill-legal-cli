package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// limiter enforces one in-flight request per origin and a minimum spacing
// between request starts, both within this process and, through a lock file
// and a timestamp file under StateDir, across concurrent pill-legal processes.
// A Retry-After seen on any response pushes the origin's next slot out.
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

const staleLock = 5 * time.Minute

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
func (l *limiter) acquire(ctx context.Context, origin string) (func(time.Duration), error) {
	if !safeOrigin.MatchString(origin) {
		return nil, &Error{Code: "policy", Message: "bad origin"}
	}
	m := l.originMutex(origin)
	m.Lock()
	unlockFile := func() {}
	if l.dir != "" {
		u, err := l.lockFile(ctx, origin)
		if err != nil {
			m.Unlock()
			return nil, err
		}
		unlockFile = u
	}
	st := l.load(origin)
	now := time.Now()
	next := time.UnixMilli(st.LastStart).Add(l.interval)
	if nb := time.UnixMilli(st.NotBefore); nb.After(next) {
		next = nb
	}
	wait := next.Sub(now)
	if wait > l.maxWait {
		unlockFile()
		m.Unlock()
		return nil, &Error{Code: "rate_limited", RetryAfter: wait, Message: fmt.Sprintf("origin %s is cooling down for %s (honoring Retry-After)", origin, wait.Round(time.Second))}
	}
	if err := l.sleep(ctx, wait); err != nil {
		unlockFile()
		m.Unlock()
		return nil, &Error{Code: "network", Message: "cancelled while waiting for rate limit"}
	}
	st.LastStart = time.Now().UnixMilli()
	l.store(origin, st)
	return func(retryAfter time.Duration) {
		if retryAfter > 0 {
			s := l.load(origin)
			if nb := time.Now().Add(retryAfter).UnixMilli(); nb > s.NotBefore {
				s.NotBefore = nb
				l.store(origin, s)
			}
		}
		unlockFile()
		m.Unlock()
	}, nil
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

// lockFile takes a cross-process exclusive lock using O_EXCL creation, which
// is portable across Linux, macOS and Windows without cgo or syscalls.
func (l *limiter) lockFile(ctx context.Context, origin string) (func(), error) {
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return nil, &Error{Code: "policy", Message: "cannot create rate-limit state dir"}
	}
	p := filepath.Join(l.dir, origin+".lock")
	deadline := time.Now().Add(l.maxWait + staleLock)
	for {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintf(f, "%d\n", os.Getpid())
			f.Close()
			return func() { os.Remove(p) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, &Error{Code: "policy", Message: "cannot create rate-limit lock"}
		}
		if fi, serr := os.Stat(p); serr == nil && time.Since(fi.ModTime()) > staleLock {
			os.Remove(p) // holder crashed; a request never runs this long
			continue
		}
		if time.Now().After(deadline) {
			return nil, &Error{Code: "rate_limited", Message: "timed out waiting for another pill-legal process"}
		}
		if err := l.sleep(ctx, 200*time.Millisecond); err != nil {
			return nil, &Error{Code: "network", Message: "cancelled while waiting for rate-limit lock"}
		}
	}
}
