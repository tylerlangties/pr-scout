// Package cache keeps recent review results so the same diff isn't sent to a
// model twice: a push that fails after the review, a retry, or a push to a
// second remote reuses the answer instead of spending another request.
//
// Entries are keyed by a hash of everything that shapes the model's answer
// (see Key) and hold the raw result, before dismissals and ignore markers are
// applied, so those still take effect on a cached review.
package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tylerlangties/pr-scout/internal/review"
)

// Version is part of every key. Bump it when the stored format or the
// meaning of a cached result changes, so old entries stop matching.
const Version = "1"

// MaxEntries caps how many results are kept; the oldest go first.
const MaxEntries = 50

// Entry is one cached review.
type Entry struct {
	At       time.Time      `json:"at"`
	Provider string         `json:"provider"`
	Result   *review.Result `json:"result"`
}

// Cache is a directory of entries, one JSON file per key.
type Cache struct {
	dir string
	ttl time.Duration
}

// New returns a cache in dir whose entries expire after ttl.
func New(dir string, ttl time.Duration) *Cache { return &Cache{dir: dir, ttl: ttl} }

// Dir returns where entries are stored.
func (c *Cache) Dir() string { return c.dir }

// Key hashes parts into a cache key. Each part is length-prefixed so
// ("ab", "c") and ("a", "bc") give different keys.
func Key(parts ...string) string {
	h := sha256.New()
	fmt.Fprintf(h, "prscout-cache-v%s\n", Version)
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s\n", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (c *Cache) path(key string) string { return filepath.Join(c.dir, key+".json") }

// Get returns the entry for key if there is one younger than the TTL.
// Unreadable or corrupt entries count as misses.
func (c *Cache) Get(key string) (*Entry, bool) {
	data, err := os.ReadFile(c.path(key))
	if err != nil {
		return nil, false
	}
	var e Entry
	if json.Unmarshal(data, &e) != nil || e.Result == nil {
		return nil, false
	}
	if c.ttl > 0 && time.Since(e.At) > c.ttl {
		return nil, false
	}
	return &e, true
}

// Put stores r under key and prunes expired and excess entries.
func (c *Cache) Put(key, provider string, r *review.Result) error {
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(Entry{At: time.Now().UTC(), Provider: provider, Result: r})
	if err != nil {
		return err
	}
	// Write to a temp file and rename, so a concurrent push never reads a
	// half-written entry.
	tmp, err := os.CreateTemp(c.dir, "tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), c.path(key)); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	c.prune()
	return nil
}

type file struct {
	path string
	mod  time.Time
	size int64
}

func (c *Cache) files() ([]file, error) {
	des, err := os.ReadDir(c.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []file
	for _, d := range des {
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".json") {
			continue
		}
		info, err := d.Info()
		if err != nil {
			continue
		}
		out = append(out, file{filepath.Join(c.dir, d.Name()), info.ModTime(), info.Size()})
	}
	return out, nil
}

// prune removes expired entries, then the oldest beyond MaxEntries.
// Errors are ignored: pruning is housekeeping.
func (c *Cache) prune() {
	fs, err := c.files()
	if err != nil {
		return
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].mod.After(fs[j].mod) })
	for i, f := range fs {
		if i >= MaxEntries || (c.ttl > 0 && time.Since(f.mod) > c.ttl) {
			os.Remove(f.path)
		}
	}
}

// Stats returns how many entries are stored and their total size.
func (c *Cache) Stats() (n int, size int64, err error) {
	fs, err := c.files()
	for _, f := range fs {
		size += f.size
	}
	return len(fs), size, err
}

// Clear removes every entry and returns how many there were.
func (c *Cache) Clear() (int, error) {
	fs, err := c.files()
	if err != nil {
		return 0, err
	}
	for _, f := range fs {
		if err := os.Remove(f.path); err != nil {
			return 0, err
		}
	}
	return len(fs), nil
}
