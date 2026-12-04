package git

import (
	"regexp"
	"strings"
)

// Matcher matches slash-separated paths against glob patterns.
// "*" matches within one path segment, "**" across segments, and a pattern
// without a slash matches the file name in any folder (like .gitignore).
type Matcher struct{ res []*regexp.Regexp }

// NewMatcher compiles patterns.
func NewMatcher(patterns []string) *Matcher {
	m := &Matcher{}
	for _, p := range patterns {
		p = strings.TrimPrefix(strings.TrimSpace(p), "./")
		if p == "" {
			continue
		}
		if !strings.Contains(p, "/") {
			p = "**/" + p
		}
		m.res = append(m.res, regexp.MustCompile(globToRegexp(p)))
	}
	return m
}

// Match reports whether path matches any pattern.
func (m *Matcher) Match(path string) bool {
	for _, re := range m.res {
		if re.MatchString(path) {
			return true
		}
	}
	return false
}

func globToRegexp(p string) string {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case strings.HasPrefix(p[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(p[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return b.String()
}
