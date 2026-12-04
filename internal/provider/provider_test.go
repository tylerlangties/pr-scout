package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tylerlangties/pr-scout/internal/review"
)

var testReq = review.Request{Prompt: "p", Schema: review.SchemaFor(false)}

const reviewJSON = `{"summary":"s","findings":[{"severity":"medium","file":"a.go","line":4,"title":"t","detail":"d"}]}`

func TestOpenAICompatible(t *testing.T) {
	var gotAuth, gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		var body struct{ Model string }
		json.NewDecoder(r.Body).Decode(&body)
		gotModel = body.Model
		// Local models often wrap JSON in prose; Parse must cope.
		content := "Sure!\n```json\n" + reviewJSON + "\n```"
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": content}, "finish_reason": "stop"}},
		})
	}))
	defer srv.Close()

	p := &OpenAI{Name: "ollama", BaseURL: srv.URL + "/v1/", APIKey: "k", Model: "qwen", MaxTokens: 100}
	r, err := p.Review(context.Background(), testReq)
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer k" || gotModel != "qwen" {
		t.Errorf("auth=%q model=%q", gotAuth, gotModel)
	}
	if len(r.Findings) != 1 || r.Findings[0].Line != 4 {
		t.Errorf("unexpected result %+v", r)
	}
}

func TestOpenAIConnectionRefused(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := (&OpenAI{Name: "ollama", BaseURL: url, Model: "m"}).Review(context.Background(), testReq)
	if err == nil || !strings.Contains(err.Error(), "is the server running") {
		t.Errorf("want friendly connection error, got %v", err)
	}
}

func TestAnthropic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "k" || r.URL.Path != "/v1/messages" {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":"bad"}`))
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["tool_choice"].(map[string]any)["name"] != "submit_review" {
			t.Error("tool_choice not forced")
		}
		w.Write([]byte(`{"stop_reason":"tool_use","content":[{"type":"tool_use","name":"submit_review","input":` + reviewJSON + `}]}`))
	}))
	defer srv.Close()

	r, err := (&Anthropic{BaseURL: srv.URL, APIKey: "k", Model: "m", MaxTokens: 10}).Review(context.Background(), testReq)
	if err != nil {
		t.Fatal(err)
	}
	if r.Summary != "s" {
		t.Errorf("unexpected result %+v", r)
	}
	if _, err := (&Anthropic{BaseURL: srv.URL, APIKey: "wrong", Model: "m"}).Review(context.Background(), testReq); err == nil {
		t.Error("expected auth error")
	}
}

func TestClaudeCode(t *testing.T) {
	dir := t.TempDir()
	// A fake claude that checks its flags and prints a CLI-style result.
	script := `#!/bin/sh
case "$*" in *--json-schema*--tools*) ;; *) echo "missing flags: $*" >&2; exit 3;; esac
cat > /dev/null
printf '%s\n' '{"type":"result","is_error":false,"result":"","structured_output":` + reviewJSON + `}'
`
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := (&ClaudeCode{Binary: bin, Dir: dir}).Review(context.Background(), testReq)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Findings) != 1 {
		t.Errorf("unexpected result %+v", r)
	}

	errScript := "#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '{\"is_error\":true,\"subtype\":\"error_during_execution\",\"result\":\"not logged in\"}'\n"
	os.WriteFile(bin, []byte(errScript), 0o755)
	if _, err := (&ClaudeCode{Binary: bin, Dir: dir}).Review(context.Background(), testReq); err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Errorf("want CLI error surfaced, got %v", err)
	}
}

func TestNewValidates(t *testing.T) {
	t.Setenv("PRSCOUT_TEST_KEY", "")
	if _, err := New("anthropic", configProvider("anthropic", "m", "PRSCOUT_TEST_KEY"), "."); err == nil {
		t.Error("missing API key accepted")
	}
	if _, err := New("ollama", configProvider("openai", "", ""), "."); err == nil || !strings.Contains(err.Error(), "set a model") {
		t.Errorf("missing model accepted: %v", err)
	}
}
