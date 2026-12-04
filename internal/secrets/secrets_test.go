package secrets

import (
	"strings"
	"testing"
)

// Test values are assembled at runtime so this file doesn't trip scanners.
var (
	awsKey  = "AKIA" + "IOSFODNN7" + "EXAMPLE"
	ghToken = "ghp_" + strings.Repeat("aB3dE5", 6)
	pwd     = "x9$Lq2!vRt8#Wm4z"
)

func diff(lines ...string) string {
	return "diff --git a/cfg.go b/cfg.go\n--- a/cfg.go\n+++ b/cfg.go\n@@ -1,2 +10,6 @@\n" + strings.Join(lines, "\n")
}

func TestScan(t *testing.T) {
	d := diff(
		" package cfg",
		"-old := 1",
		`+var key = "`+awsKey+`"`,
		`+token := "`+ghToken+`" // and the same one again: `+ghToken,
		`+password = "`+pwd+`"`,
		`+password = "changeme-changeme"`, // low entropy placeholder
		"+-----BEGIN RSA PRIVATE KEY-----",
	)
	hits := Scan(d)
	got := map[string]int{}
	for _, h := range hits {
		got[h.Rule] = h.Line
	}
	want := map[string]int{"AWS access key": 11, "GitHub token": 12, "hard-coded secret": 13, "private key": 15}
	for rule, line := range want {
		if got[rule] != line {
			t.Errorf("%s: line %d, want %d (all hits: %+v)", rule, got[rule], line, hits)
		}
	}
	if len(hits) != len(want) {
		t.Errorf("got %d hits, want %d: %+v", len(hits), len(want), hits)
	}
	if hits[0].File != "cfg.go" {
		t.Errorf("file = %q", hits[0].File)
	}
}

func TestScanIgnoresRemovedAndMarkedLines(t *testing.T) {
	d := diff(
		"-old = \""+awsKey+"\"",
		"+// prscout:ignore test fixture",
		"+fixture = \""+awsKey+"\"",
		"+other = \""+awsKey+"\" // prscout:ignore",
	)
	if hits := Scan(d); len(hits) != 0 {
		t.Errorf("expected no hits, got %+v", hits)
	}
}

func TestRedact(t *testing.T) {
	d := diff(`+var key = "` + awsKey + `"`)
	out := Redact(d, Scan(d))
	if strings.Contains(out, awsKey) || !strings.Contains(out, "[REDACTED:AWS access key]") {
		t.Errorf("not redacted:\n%s", out)
	}
}
