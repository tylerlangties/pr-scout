// Package dismiss remembers findings the user marked as not an issue, so the
// same false positive doesn't block them twice.
//
// Model output varies from run to run, so a dismissal is matched by file and
// the text of the flagged line, which survives line numbers shifting. The
// dismissals are also shown to the model, which catches rewordings that land
// on a different line.
package dismiss

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Entry is one dismissed finding.
type Entry struct {
	File  string    `json:"file"`
	Title string    `json:"title"`
	Code  string    `json:"code,omitempty"` // trimmed text of the flagged line
	At    time.Time `json:"dismissed_at"`
}

// Store is the dismissal list kept in the repo's git directory.
type Store struct {
	path    string
	Entries []Entry
}

// Load reads the store at path; a missing file is an empty store.
func Load(path string) (*Store, error) {
	s := &Store{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &s.Entries); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// Save writes the store.
func (s *Store) Save() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.Entries, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, append(data, '\n'), 0o644)
}

// Path returns where the store lives.
func (s *Store) Path() string { return s.path }

// Add records a dismissal.
func (s *Store) Add(file, title, code string) {
	s.Entries = append(s.Entries, Entry{File: file, Title: title, Code: strings.TrimSpace(code), At: time.Now().UTC()})
}

// Matches reports whether a finding at file, on a line reading code, was
// dismissed before.
func (s *Store) Matches(file, code string) bool {
	code = strings.TrimSpace(code)
	if code == "" {
		return false
	}
	for _, e := range s.Entries {
		if e.File == file && e.Code == code {
			return true
		}
	}
	return false
}

// Hints describes the dismissals for files under review, for the prompt.
func (s *Store) Hints(files []string) []string {
	want := map[string]bool{}
	for _, f := range files {
		want[f] = true
	}
	var out []string
	for _, e := range s.Entries {
		if !want[e.File] {
			continue
		}
		h := fmt.Sprintf("%s: %q", e.File, e.Title)
		if e.Code != "" {
			h += fmt.Sprintf(" (on the line `%s`)", e.Code)
		}
		out = append(out, h)
	}
	return out
}
