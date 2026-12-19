// Package cache stores bulk provider downloads (WBL workbook, Taiwan law
// archive, German TOC) under $XDG_CACHE_HOME/pill-legal with 0700 directories,
// 0600 files and atomic renames.
package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"time"
)

// Meta describes a cached object.
type Meta struct {
	URL          string `json:"url"`
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"last_modified,omitempty"`
	FetchedAt    string `json:"fetched_at"`
	SHA256       string `json:"sha256"`
	Edition      string `json:"edition,omitempty"`
	Bytes        int    `json:"bytes"`
}

// Dir resolves the pill-legal cache root (XDG_CACHE_HOME first).
func Dir() (string, error) {
	if x := os.Getenv("XDG_CACHE_HOME"); x != "" && filepath.IsAbs(x) {
		return filepath.Join(x, "pill-legal"), nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "pill-legal"), nil
}

// Store is a cache rooted at one directory.
type Store struct{ root string }

var keyRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,80}$`)

// Open creates (0700) and returns the store.
func Open(root string) (*Store, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("cannot create cache dir %s (set XDG_CACHE_HOME to a writable directory): %w", root, err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(root, 0o700); err != nil {
			return nil, fmt.Errorf("cannot set 0700 on cache dir %s: %w", root, err)
		}
	}
	return &Store{root: root}, nil
}

// Root returns the directory.
func (s *Store) Root() string { return s.root }

// Sub returns a subdirectory path (created 0700).
func (s *Store) Sub(name string) (string, error) {
	if !keyRE.MatchString(name) {
		return "", errors.New("cache: bad key")
	}
	p := filepath.Join(s.root, name)
	return p, os.MkdirAll(p, 0o700)
}

// Get returns cached bytes and meta for key.
func (s *Store) Get(key string) ([]byte, *Meta, error) {
	if !keyRE.MatchString(key) {
		return nil, nil, errors.New("cache: bad key")
	}
	mb, err := os.ReadFile(filepath.Join(s.root, key+".meta.json"))
	if err != nil {
		return nil, nil, err
	}
	var m Meta
	if err := json.Unmarshal(mb, &m); err != nil {
		return nil, nil, err
	}
	b, err := os.ReadFile(filepath.Join(s.root, key))
	if err != nil {
		return nil, nil, err
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != m.SHA256 {
		return nil, nil, errors.New("cache: checksum mismatch")
	}
	return b, &m, nil
}

// Put atomically writes data and meta for key.
func (s *Store) Put(key string, data []byte, m Meta) error {
	if !keyRE.MatchString(key) {
		return errors.New("cache: bad key")
	}
	sum := sha256.Sum256(data)
	m.SHA256 = hex.EncodeToString(sum[:])
	m.Bytes = len(data)
	if m.FetchedAt == "" {
		m.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := WriteAtomic(filepath.Join(s.root, key), data); err != nil {
		return err
	}
	mb, _ := json.MarshalIndent(m, "", "  ")
	return WriteAtomic(filepath.Join(s.root, key+".meta.json"), mb)
}

// Touch refreshes FetchedAt after a 304 revalidation.
func (s *Store) Touch(key string, m *Meta) error {
	m.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	mb, _ := json.MarshalIndent(m, "", "  ")
	return WriteAtomic(filepath.Join(s.root, key+".meta.json"), mb)
}

// Age reports how old a meta's fetch is.
func (m *Meta) Age() time.Duration {
	t, err := time.Parse(time.RFC3339, m.FetchedAt)
	if err != nil {
		return 1 << 62
	}
	return time.Since(t)
}

// WriteAtomic writes via a 0600 temp file in the same directory and renames.
func WriteAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(name)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	ok = true
	return nil
}
