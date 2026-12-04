// Package secrets finds likely credentials in the lines a diff adds, so they
// can be reported and masked before the diff is sent to a model.
package secrets

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Hit is one likely secret.
type Hit struct {
	File  string
	Line  int    // line number in the new file
	Rule  string // e.g. "AWS access key"
	Value string // the matched secret, used for masking; never printed
}

type rule struct {
	name string
	re   *regexp.Regexp
	// group is the submatch holding the secret (0 = whole match).
	group int
	// minEntropy filters out placeholders like "changeme" for generic rules.
	minEntropy float64
}

var rules = []rule{
	{name: "private key", re: regexp.MustCompile(`-----BEGIN (?:[A-Z]+ )*PRIVATE KEY-----`)},
	{name: "AWS access key", re: regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{name: "GitHub token", re: regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{60,})\b`)},
	{name: "GitLab token", re: regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}\b`)},
	{name: "Slack token", re: regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}\b`)},
	{name: "Stripe key", re: regexp.MustCompile(`\b[rs]k_live_[A-Za-z0-9]{20,}\b`)},
	{name: "Google API key", re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	{name: "Anthropic API key", re: regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`)},
	{name: "OpenAI API key", re: regexp.MustCompile(`\bsk-(?:proj-|svcacct-)?[A-Za-z0-9_-]{32,}`)},
	{name: "JSON web token", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)},
	{name: "credentials in URL", re: regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^\s:/@'"]+:([^\s:/@'"]{6,})@`), group: 1},
	{
		// password = "…", apiKey: '…', SECRET_TOKEN="…"
		name:       "hard-coded secret",
		re:         regexp.MustCompile(`(?i)(?:passw(?:or)?d|secret|token|api[_-]?key|access[_-]?key|auth)[\w-]*["']?\s*(?:=|:|:=)\s*["']([^"'\s]{12,})["']`),
		group:      1,
		minEntropy: 3.5,
	},
}

// IgnoreMarker on a line, or the line above it, silences findings there.
const IgnoreMarker = "prscout:ignore"

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// Scan checks the added lines of a unified diff.
func Scan(diff string) []Hit {
	var hits []Hit
	file, line, prev := "", 0, ""
	inHunk := false
	for _, l := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			inHunk = false
		case strings.HasPrefix(l, "+++ "):
			file = strings.TrimPrefix(strings.TrimPrefix(l, "+++ "), "b/")
			continue
		}
		if m := hunkHeader.FindStringSubmatch(l); m != nil {
			line, _ = strconv.Atoi(m[1])
			inHunk, prev = true, ""
			continue
		}
		if !inHunk || l == "" {
			continue
		}
		switch l[0] {
		case '+':
			text := l[1:]
			if !strings.Contains(text, IgnoreMarker) && !strings.Contains(prev, IgnoreMarker) {
				hits = append(hits, scanLine(file, line, text)...)
			}
			prev = text
			line++
		case ' ':
			prev = l[1:]
			line++
		}
	}
	return hits
}

func scanLine(file string, line int, text string) []Hit {
	var hits []Hit
	seen := map[string]bool{}
	for _, r := range rules {
		for _, m := range r.re.FindAllStringSubmatch(text, -1) {
			v := m[r.group]
			if seen[v] || (r.minEntropy > 0 && entropy(v) < r.minEntropy) {
				continue
			}
			seen[v] = true
			hits = append(hits, Hit{File: file, Line: line, Rule: r.name, Value: v})
		}
	}
	return hits
}

// entropy is the Shannon entropy of s in bits per character. Real keys
// score around 4 or more; words and placeholders score lower.
func entropy(s string) float64 {
	counts := map[rune]int{}
	for _, r := range s {
		counts[r]++
	}
	n := float64(len([]rune(s)))
	var h float64
	for _, c := range counts {
		p := float64(c) / n
		h -= p * math.Log2(p)
	}
	return h
}

// Redact replaces every hit's value in text with a [REDACTED:rule] marker.
// Longer values go first so overlapping matches mask fully.
func Redact(text string, hits []Hit) string {
	sorted := append([]Hit(nil), hits...)
	sort.Slice(sorted, func(i, j int) bool { return len(sorted[i].Value) > len(sorted[j].Value) })
	for _, h := range sorted {
		text = strings.ReplaceAll(text, h.Value, "[REDACTED:"+h.Rule+"]")
	}
	return text
}
