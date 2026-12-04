package review

import (
	"strings"
	"testing"
)

func TestParseTolerantOfWrapping(t *testing.T) {
	text := "Here is my review:\n```json\n" +
		`{"summary":"ok","findings":[
		  {"severity":"LOW","file":"a.go","line":3,"title":"t1","detail":"d"},
		  {"severity":"high","file":"b.go","line":9,"title":"t2","detail":"d"},
		  {"severity":"weird","file":"a.go","line":1,"title":"t3","detail":"d"}]}` +
		"\n```"
	r, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Findings) != 3 {
		t.Fatalf("got %d findings", len(r.Findings))
	}
	if r.Findings[0].Severity != High {
		t.Errorf("findings not sorted worst first: %+v", r.Findings)
	}
	if r.Findings[1].Line != 1 || r.Findings[1].Severity != Low {
		t.Errorf("unknown severity should become low and sort by line: %+v", r.Findings[1])
	}
}

func TestParseErrors(t *testing.T) {
	for _, in := range []string{"", "no json here", "{not json}"} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) should fail", in)
		}
	}
}

func TestBlocking(t *testing.T) {
	r := &Result{Findings: []Finding{{Severity: High}, {Severity: Medium}, {Severity: Low}}}
	for failOn, want := range map[string]int{"none": 0, "high": 1, "medium": 2, "low": 3} {
		if got := len(r.Blocking(failOn)); got != want {
			t.Errorf("Blocking(%q) = %d, want %d", failOn, got, want)
		}
	}
}

func TestBuildIncludesSections(t *testing.T) {
	p := Build(Input{Diff: "DIFF", Commits: []string{"fix bug"}, Rules: "no globals", DroppedFiles: []string{"big.go"}, JSONInPrompt: true})
	for _, want := range []string{"## Project rules\nno globals", "- fix bug", "- big.go", `"findings"`, "DIFF"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
	if strings.Contains(Build(Input{Diff: "x"}), "## Output") {
		t.Error("schema should be omitted when JSONInPrompt is false")
	}
}
