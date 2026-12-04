package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadLayers(t *testing.T) {
	dir := t.TempDir()
	global := filepath.Join(dir, "global.yml")
	repo := filepath.Join(dir, "repo")
	os.MkdirAll(repo, 0o755)

	os.WriteFile(global, []byte("provider: ollama\nproviders:\n  ollama:\n    model: qwen2.5-coder\n"), 0o644)
	os.WriteFile(filepath.Join(repo, RepoFile), []byte(
		"fail_on: high\ntimeout: 90s\nproviders:\n  ollama:\n    max_tokens: 2000\n  work:\n    type: openai\n    base_url: http://x/v1\n    model: m\n"), 0o644)
	t.Setenv("PRSCOUT_CONFIG", global)
	t.Setenv("PRSCOUT_PROVIDER", "")

	cfg, err := Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != "ollama" || cfg.FailOn != "high" || cfg.Timeout.Duration != 90*time.Second {
		t.Errorf("top-level fields not layered: %+v", cfg)
	}
	o := cfg.Providers["ollama"]
	if o.Model != "qwen2.5-coder" || o.MaxTokens != 2000 || o.BaseURL != "http://localhost:11434/v1" || o.Type != "openai" {
		t.Errorf("ollama provider not merged field by field: %+v", o)
	}
	if cfg.Providers["work"].Model != "m" {
		t.Error("custom provider missing")
	}
	if _, ok := cfg.Providers["claude-code"]; !ok {
		t.Error("built-in providers lost")
	}
	if len(cfg.Ignore) == 0 {
		t.Error("default ignore list lost")
	}
}

func TestValidate(t *testing.T) {
	c := Default()
	c.FailOn = "critical"
	if c.Validate() == nil {
		t.Error("bad fail_on accepted")
	}
	c = Default()
	c.Provider = "nope"
	if c.Validate() == nil {
		t.Error("unknown provider accepted")
	}
}
