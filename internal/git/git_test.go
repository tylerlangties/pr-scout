package git

import (
	"strings"
	"testing"
)

func TestMatcher(t *testing.T) {
	m := NewMatcher([]string{"**/*.lock", "vendor/**", "go.sum", "docs/*.md"})
	cases := map[string]bool{
		"yarn.lock":            true,
		"web/app/yarn.lock":    true,
		"vendor/x/y.go":        true,
		"go.sum":               true,
		"sub/go.sum":           true, // no slash: matches in any folder
		"docs/a.md":            true,
		"docs/deep/a.md":       false,
		"src/vendor.go":        false,
		"main.go":              false,
		"internal/lockfile.go": false,
	}
	for path, want := range cases {
		if got := m.Match(path); got != want {
			t.Errorf("Match(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestParsePrePush(t *testing.T) {
	in := "refs/heads/feat abc refs/heads/feat " + ZeroSHA + "\n\nrefs/heads/old " + ZeroSHA + " refs/heads/old def\n"
	ups, err := ParsePrePush(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(ups) != 2 {
		t.Fatalf("got %d updates, want 2", len(ups))
	}
	if !ups[0].IsNewBranch() || ups[0].IsDelete() {
		t.Errorf("first update should be a new branch: %+v", ups[0])
	}
	if !ups[1].IsDelete() {
		t.Errorf("second update should be a delete: %+v", ups[1])
	}
	if _, err := ParsePrePush(strings.NewReader("bad line\n")); err == nil {
		t.Error("expected error for malformed line")
	}
}

const sampleDiff = `diff --git a/a.go b/a.go
index 1..2 100644
--- a/a.go
+++ b/a.go
@@ -10,3 +10,4 @@ func x() {
 	a := 1
-	b := 2
+	b := 3
+	c := 4
 	return
diff --git a/b.go b/b.go
--- a/b.go
+++ b/b.go
@@ -1 +1 @@
-old
+new`

func TestAnnotate(t *testing.T) {
	got := Annotate(sampleDiff)
	for _, want := range []string{
		"   10 |  \ta := 1",
		"      | -\tb := 2",
		"   11 | +\tb := 3",
		"   12 | +\tc := 4",
		"   13 |  \treturn",
		"    1 | +new",
		"+++ b/a.go", // headers untouched
	} {
		if !strings.Contains(got, want) {
			t.Errorf("annotated diff missing %q:\n%s", want, got)
		}
	}
}

func TestTruncate(t *testing.T) {
	if out, dropped := Truncate(sampleDiff, 0); out != sampleDiff || dropped != nil {
		t.Error("max 0 should disable truncation")
	}
	// Room for b.go's section only.
	out, dropped := Truncate(sampleDiff, 100)
	if len(dropped) != 1 || dropped[0] != "a.go" {
		t.Errorf("dropped = %v, want [a.go]", dropped)
	}
	if !strings.Contains(out, "b/b.go") || strings.Contains(out, "a/a.go") {
		t.Errorf("unexpected truncated diff:\n%s", out)
	}
}
