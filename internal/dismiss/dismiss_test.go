package dismiss

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prscout", "dismissed.json")
	s, err := Load(path)
	if err != nil || len(s.Entries) != 0 {
		t.Fatalf("empty load: %v %+v", err, s)
	}
	s.Add("a.go", "Unchecked error", "  x, _ := f()  ")
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Matches("a.go", "x, _ := f()") {
		t.Error("should match same file and code, ignoring indentation")
	}
	if s.Matches("b.go", "x, _ := f()") || s.Matches("a.go", "y := 1") || s.Matches("a.go", "") {
		t.Error("matched the wrong finding")
	}
	h := s.Hints([]string{"a.go", "c.go"})
	if len(h) != 1 || !strings.Contains(h[0], "Unchecked error") {
		t.Errorf("hints = %q", h)
	}
	if len(s.Hints([]string{"c.go"})) != 0 {
		t.Error("hints should be limited to reviewed files")
	}
}
