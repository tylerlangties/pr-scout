package provider

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Trimmed from a real `copilot -s --output-format json` run.
const copilotStream = `{"type":"session.start","data":{"sessionId":"s","copilotVersion":"1.0.120"}}
{"type":"session.mcp_server_status_changed","data":{"serverName":"x","status":"pending"},"ephemeral":true}
{"type":"assistant.message","data":{"content":"Let me look.","phase":"commentary","model":"gpt-6-luna","outputTokens":5}}
{"type":"assistant.message","data":{"content":"` + "```json\\n" + `{\"summary\":\"s\",\"findings\":[{\"severity\":\"high\",\"file\":\"a.go\",\"line\":2,\"title\":\"t\",\"detail\":\"d\"}]}` + "\\n```" + `","phase":"final_answer","model":"gpt-6-luna","outputTokens":40}}
{"type":"assistant.turn_end","data":{"turnId":"0"}}
{"type":"result","timestamp":"t","sessionId":"s","exitCode":0,"usage":{"premiumRequests":1,"totalApiDurationMs":665}}
`

func TestParseCopilotStream(t *testing.T) {
	run, err := parseCopilotStream(strings.NewReader(copilotStream))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(run.Answer, `"findings"`) || strings.Contains(run.Answer, "Let me look") {
		t.Errorf("answer = %q", run.Answer)
	}
	u := run.Usage
	if u.Model != "gpt-6-luna" || u.PremiumRequests != 1 || u.OutputTokens != 45 {
		t.Errorf("usage = %+v", u)
	}
	if got := u.String(); got != "gpt-6-luna · 1 premium request · 45 output tokens" {
		t.Errorf("usage string = %q", got)
	}

	_, err = parseCopilotStream(strings.NewReader(`{"type":"session.error","data":{"errorType":"query","message":"Execution failed: Model \"x\" is not available."}}` + "\n"))
	if err == nil || !strings.Contains(err.Error(), `Model "x" is not available`) {
		t.Errorf("want session error, got %v", err)
	}
}

func TestCopilotProvider(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "copilot")
	// The fake checks the safety flags, records the prompt and replays a stream.
	stream := filepath.Join(dir, "stream.jsonl")
	os.WriteFile(stream, []byte(copilotStream), 0o644)
	script := `#!/bin/sh
case "$*" in *--available-tools=*--model\ m1*|*--model\ m1*--available-tools=*) ;; *) echo "bad flags: $*" >&2; exit 3;; esac
case "$*" in *--disable-builtin-mcps*) ;; *) echo "mcps not disabled" >&2; exit 3;; esac
cat > "` + dir + `/prompt.txt"
cat "` + stream + `"
`
	os.WriteFile(bin, []byte(script), 0o755)

	p := &Copilot{Binary: bin, Dir: dir, Model: "m1"}
	r, err := p.Review(context.Background(), testReq)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Findings) != 1 || r.Usage == nil || r.Usage.PremiumRequests != 1 {
		t.Errorf("result %+v usage %+v", r, r.Usage)
	}
	if prompt, _ := os.ReadFile(filepath.Join(dir, "prompt.txt")); string(prompt) != testReq.Prompt {
		t.Errorf("prompt not sent on stdin: %q", prompt)
	}

	// Agentic mode keeps tools but denies shell and writes.
	os.WriteFile(bin, []byte("#!/bin/sh\ncase \"$*\" in *--deny-tool=shell*--deny-tool=write*) ;; *) echo \"bad: $*\" >&2; exit 3;; esac\ncat >/dev/null\ncat \""+stream+"\"\n"), 0o755)
	if _, err := (&Copilot{Binary: bin, Dir: dir, Agentic: true}).Review(context.Background(), testReq); err != nil {
		t.Errorf("agentic: %v", err)
	}

	// A failing CLI surfaces its stderr.
	os.WriteFile(bin, []byte("#!/bin/sh\ncat >/dev/null\necho 'not logged in' >&2\nexit 1\n"), 0o755)
	if _, err := p.Review(context.Background(), testReq); err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Errorf("want stderr surfaced, got %v", err)
	}
}
