package git

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// Annotate prefixes each added and context line of a unified diff with its
// line number in the new file, so the model can cite exact lines instead
// of counting from hunk headers. Removed lines get a blank gutter.
//
//	42 | +	return nil
//	   | -	return err
func Annotate(diff string) string {
	var b strings.Builder
	b.Grow(len(diff) + len(diff)/4)
	line := 0
	inHunk := false
	for _, l := range strings.Split(diff, "\n") {
		if m := hunkHeader.FindStringSubmatch(l); m != nil {
			line, _ = strconv.Atoi(m[1])
			inHunk = true
			b.WriteString(l + "\n")
			continue
		}
		if strings.HasPrefix(l, "diff --git ") {
			inHunk = false
		}
		if !inHunk || l == "" {
			b.WriteString(l + "\n")
			continue
		}
		switch l[0] {
		case '+', ' ':
			fmt.Fprintf(&b, "%5d | %s\n", line, l)
			line++
		case '-':
			fmt.Fprintf(&b, "      | %s\n", l)
		default: // "\ No newline at end of file"
			b.WriteString(l + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// Truncate keeps whole per-file sections of diff until max bytes and returns
// the kept diff plus the paths of files it had to drop.
func Truncate(diff string, max int) (string, []string) {
	if max <= 0 || len(diff) <= max {
		return diff, nil
	}
	sections := splitFiles(diff)
	var b strings.Builder
	var dropped []string
	for _, s := range sections {
		if b.Len()+len(s.text) > max {
			dropped = append(dropped, s.path)
			continue
		}
		b.WriteString(s.text)
	}
	return strings.TrimRight(b.String(), "\n"), dropped
}

type fileSection struct{ path, text string }

func splitFiles(diff string) []fileSection {
	var out []fileSection
	for _, part := range strings.SplitAfter(diff, "\n") {
		if strings.HasPrefix(part, "diff --git ") || len(out) == 0 {
			out = append(out, fileSection{path: diffPath(part)})
		}
		out[len(out)-1].text += part
	}
	return out
}

// diffPath extracts b/<path> from a "diff --git a/x b/x" header.
func diffPath(header string) string {
	header = strings.TrimSpace(header)
	if i := strings.LastIndex(header, " b/"); i >= 0 {
		return header[i+3:]
	}
	return header
}
