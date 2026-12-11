package cache

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tylerlangties/pr-scout/internal/review"
)

func TestKey(t *testing.T) {
	if Key("a", "b") != Key("a", "b") {
		t.Error("key is not stable")
	}
	if Key("ab", "c") == Key("a", "bc") {
		t.Error("part boundaries are ambiguous")
	}
}

func TestGetPut(t *testing.T) {
	c := New(filepath.Join(t.TempDir(), "cache"), time.Hour)
	if _, ok := c.Get("k"); ok {
		t.Fatal("hit on an empty cache")
	}
	r := &review.Result{Summary: "s", Findings: []review.Finding{{Severity: review.High, File: "a.go", Title: "t"}},
		Usage: &review.Usage{Model: "m", PremiumRequests: 1}}
	if err := c.Put("k", "copilot", r); err != nil {
		t.Fatal(err)
	}
	e, ok := c.Get("k")
	if !ok || e.Provider != "copilot" || e.Result.Summary != "s" || len(e.Result.Findings) != 1 || e.Result.Usage.Model != "m" {
		t.Fatalf("got %+v %v", e, ok)
	}
	if n, size, err := c.Stats(); n != 1 || size == 0 || err != nil {
		t.Errorf("stats = %d %d %v", n, size, err)
	}
	if n, err := c.Clear(); n != 1 || err != nil {
		t.Errorf("clear = %d %v", n, err)
	}
	if _, ok := c.Get("k"); ok {
		t.Error("hit after clear")
	}
}

func TestExpiryAndCorruption(t *testing.T) {
	dir := t.TempDir()
	c := New(dir, time.Hour)
	os.WriteFile(filepath.Join(dir, "old.json"),
		[]byte(`{"at":"2000-01-01T00:00:00Z","provider":"p","result":{"summary":"s","findings":[]}}`), 0o644)
	if _, ok := c.Get("old"); ok {
		t.Error("expired entry was returned")
	}
	os.WriteFile(filepath.Join(dir, "bad.json"), []byte("{not json"), 0o644)
	if _, ok := c.Get("bad"); ok {
		t.Error("corrupt entry was returned")
	}
}

func TestPrune(t *testing.T) {
	dir := t.TempDir()
	c := New(dir, time.Hour)
	// An expired file and more than MaxEntries fresh ones.
	stale := filepath.Join(dir, "stale.json")
	os.WriteFile(stale, []byte("{}"), 0o644)
	old := time.Now().Add(-2 * time.Hour)
	os.Chtimes(stale, old, old)
	for i := 0; i < MaxEntries+5; i++ {
		p := filepath.Join(dir, Key(string(rune('a'+i)))+".json")
		os.WriteFile(p, []byte("{}"), 0o644)
		at := time.Now().Add(-time.Duration(MaxEntries+5-i) * time.Second)
		os.Chtimes(p, at, at)
	}
	if err := c.Put("newest", "p", &review.Result{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("expired entry survived pruning")
	}
	if n, _, _ := c.Stats(); n != MaxEntries {
		t.Errorf("%d entries after pruning, want %d", n, MaxEntries)
	}
	if _, ok := c.Get("newest"); !ok {
		t.Error("pruning removed the newest entry")
	}
}
