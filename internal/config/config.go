// Package config loads pr-scout settings.
//
// Settings are layered: built-in defaults, then the user's global config
// (~/.config/prscout/config.yml), then the repository's .prscout.yml. Each
// layer only overrides the fields it sets, so a repo can pin review rules
// while each developer picks their own provider.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// RepoFile is the name of the per-repository config file.
const RepoFile = ".prscout.yml"

// Provider describes one LLM backend.
type Provider struct {
	// Type selects the adapter: "claude-code", "copilot", "anthropic" or "openai"
	// (any OpenAI-compatible API, including Ollama and LM Studio).
	Type string `yaml:"type"`
	// Model is the model name passed to the backend. Optional for claude-code.
	Model string `yaml:"model"`
	// BaseURL is the API root, e.g. http://localhost:11434/v1.
	BaseURL string `yaml:"base_url"`
	// APIKeyEnv names the environment variable holding the API key.
	// Keys are never stored in config files.
	APIKeyEnv string `yaml:"api_key_env"`
	// Agentic lets claude-code read files in the repo (Read, Grep, Glob)
	// for extra context. Slower, but catches more cross-file issues.
	Agentic bool `yaml:"agentic"`
	// MaxTokens caps the response length for API providers.
	MaxTokens int `yaml:"max_tokens"`
}

// Config is the merged configuration.
type Config struct {
	// Provider is the name of the entry in Providers to use.
	Provider  string              `yaml:"provider"`
	Providers map[string]Provider `yaml:"providers"`

	// FailOn is the lowest severity that blocks a push: high, medium, low or none.
	FailOn string `yaml:"fail_on"`
	// OnError decides what happens when the review itself fails
	// (provider down, timeout): "allow" or "block".
	OnError string `yaml:"on_error"`
	// Timeout bounds the whole review, e.g. "3m".
	Timeout Duration `yaml:"timeout"`
	// BaseBranch is the branch new branches are compared against.
	// Empty means the remote's default branch.
	BaseBranch string `yaml:"base_branch"`
	// MaxDiffBytes caps how much diff is sent to the model.
	MaxDiffBytes int `yaml:"max_diff_bytes"`
	// Ignore lists glob patterns for files to leave out of the review.
	Ignore []string `yaml:"ignore"`
	// Rules is free-form guidance added to the review prompt.
	Rules string `yaml:"rules"`
	// Notify shows a desktop notification when a review takes longer
	// than NotifyAfter, in case you switched windows while waiting.
	Notify      bool     `yaml:"notify"`
	NotifyAfter Duration `yaml:"notify_after"`
	// Secrets controls the local credential scan run before anything is
	// sent to a model: "block" the push, "warn", or "off". Found values are
	// masked in the diff either way.
	Secrets string `yaml:"secrets"`
	// Interactive offers fix / dismiss / push-anyway choices when a push is
	// blocked and a terminal is available.
	Interactive bool `yaml:"interactive"`
	// Fix chooses the agent behind the [f]ix option: "auto" (the agent
	// that reviewed, else any installed), "claude-code", "copilot" or "off".
	Fix string `yaml:"fix"`
	// PRDescription drafts a pull request title and body when a new branch
	// is pushed, in the same model call as the review.
	PRDescription bool `yaml:"pr_description"`
	// Cache reuses the review of an identical diff (same provider, model,
	// rules and commits) for CacheTTL, so retrying a push costs nothing.
	Cache    bool     `yaml:"cache"`
	CacheTTL Duration `yaml:"cache_ttl"`
}

// Duration is a time.Duration that unmarshals from strings like "90s".
type Duration struct{ time.Duration }

func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", n.Value, err)
	}
	d.Duration = v
	return nil
}

func (d Duration) MarshalYAML() (any, error) { return d.String(), nil }

// Default returns the built-in configuration.
func Default() *Config {
	return &Config{
		Provider: "claude-code",
		Providers: map[string]Provider{
			"claude-code": {Type: "claude-code"},
			"copilot":     {Type: "copilot"},
			"anthropic":   {Type: "anthropic", Model: "claude-sonnet-5-5", APIKeyEnv: "ANTHROPIC_API_KEY"},
			"openai":      {Type: "openai", BaseURL: "https://api.openai.com/v1", APIKeyEnv: "OPENAI_API_KEY"},
			"ollama":      {Type: "openai", BaseURL: "http://localhost:11434/v1"},
			"lmstudio":    {Type: "openai", BaseURL: "http://localhost:1234/v1"},
		},
		FailOn:       "none",
		OnError:      "allow",
		Timeout:      Duration{3 * time.Minute},
		MaxDiffBytes: 200_000,
		Notify:       true,
		NotifyAfter:  Duration{20 * time.Second},
		Secrets:      "block",
		Interactive:  true,
		Fix:          "auto",
		Cache:        true,
		CacheTTL:     Duration{24 * time.Hour},
		Ignore: []string{
			"**/*.lock", "**/package-lock.json", "**/pnpm-lock.yaml", "**/go.sum",
			"**/*.min.js", "**/*.min.css", "**/*.map", "vendor/**", "**/node_modules/**",
		},
	}
}

// GlobalPath returns the user-level config file path.
func GlobalPath() string {
	if p := os.Getenv("PRSCOUT_CONFIG"); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "prscout", "config.yml")
}

// Load builds the config for the repository rooted at repoRoot.
func Load(repoRoot string) (*Config, error) {
	cfg := Default()
	paths := []string{GlobalPath()}
	if repoRoot != "" {
		paths = append(paths, filepath.Join(repoRoot, RepoFile))
	}
	for _, p := range paths {
		if p == "" {
			continue
		}
		if err := mergeFile(cfg, p); err != nil {
			return nil, err
		}
	}
	if p := os.Getenv("PRSCOUT_PROVIDER"); p != "" {
		cfg.Provider = p
	}
	return cfg, cfg.Validate()
}

// mergeFile overlays the YAML file at path onto cfg. Fields absent from the
// file keep their current values; provider entries merge field by field.
func mergeFile(cfg *Config, path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var overlay Config
	if err := yaml.Unmarshal(data, &overlay); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	// Merge provider entries field by field, so a file can set just the
	// model of a built-in provider without restating its type and URL.
	providers := cfg.Providers
	for name, p := range overlay.Providers {
		base := providers[name]
		mergeProvider(&base, p)
		providers[name] = base
	}
	// Decode the remaining top-level fields onto cfg. Providers is detached
	// first so the decoder cannot replace the merged entries.
	cfg.Providers = nil
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	cfg.Providers = providers
	return nil
}

func mergeProvider(dst *Provider, src Provider) {
	if src.Type != "" {
		dst.Type = src.Type
	}
	if src.Model != "" {
		dst.Model = src.Model
	}
	if src.BaseURL != "" {
		dst.BaseURL = src.BaseURL
	}
	if src.APIKeyEnv != "" {
		dst.APIKeyEnv = src.APIKeyEnv
	}
	if src.MaxTokens != 0 {
		dst.MaxTokens = src.MaxTokens
	}
	dst.Agentic = dst.Agentic || src.Agentic
}

// Validate checks the config for mistakes a user is likely to make.
func (c *Config) Validate() error {
	if _, ok := c.Providers[c.Provider]; !ok {
		names := make([]string, 0, len(c.Providers))
		for n := range c.Providers {
			names = append(names, n)
		}
		return fmt.Errorf("provider %q is not defined (available: %s)", c.Provider, strings.Join(names, ", "))
	}
	switch c.FailOn {
	case "high", "medium", "low", "none":
	default:
		return fmt.Errorf("fail_on must be high, medium, low or none, got %q", c.FailOn)
	}
	switch c.Secrets {
	case "block", "warn", "off":
	default:
		return fmt.Errorf("secrets must be block, warn or off, got %q", c.Secrets)
	}
	switch c.Fix {
	case "auto", "claude-code", "copilot", "off":
	default:
		return fmt.Errorf("fix must be auto, claude-code, copilot or off, got %q", c.Fix)
	}
	if c.CacheTTL.Duration < 0 {
		return fmt.Errorf("cache_ttl must not be negative, got %s", c.CacheTTL.Duration)
	}
	switch c.OnError {
	case "allow", "block":
	default:
		return fmt.Errorf("on_error must be allow or block, got %q", c.OnError)
	}
	return nil
}

// Active returns the selected provider.
func (c *Config) Active() Provider { return c.Providers[c.Provider] }

// Sample is written by `prscout init`.
const Sample = `# pr-scout configuration. See https://github.com/tylerlangties/pr-scout
# Personal settings (like which provider you use) can also go in
# ~/.config/prscout/config.yml; this file overrides them per repository.

# Which provider to use. Built in: claude-code, copilot, anthropic, openai, ollama, lmstudio.
# Override per push with PRSCOUT_PROVIDER=ollama git push
provider: claude-code

# Lowest severity that blocks the push: high, medium, low or none (advisory only).
fail_on: none

# If the review itself fails (model down, timeout): allow or block the push.
on_error: allow

timeout: 3m

# Desktop notification when a review takes longer than notify_after
# (Linux and macOS; skipped in CI).
# notify: true
# notify_after: 20s

# Scan added lines for credentials before anything is sent to a model.
# block: stop the push · warn: report only · off. Values are masked either way.
# Silence a false alarm with a "prscout:ignore" comment on or above the line.
secrets: block

# When a push is blocked, offer to fix with Claude, dismiss findings, or
# push anyway (needs a terminal; skipped in CI and GUI clients).
interactive: true

# Who applies fixes from that menu: auto (the agent that reviewed, else any
# installed), claude-code, copilot, or off.
fix: auto

# Draft a pull request title and description when pushing a new branch.
# Adds a little time to the review; off by default.
pr_description: false

# Reuse the review of an identical diff (same provider, model, rules and
# commits) instead of asking the model again, e.g. when a push is retried.
# Dismissals still apply to cached reviews. Force a fresh review with
# PRSCOUT_NO_CACHE=1 git push, or prscout review --no-cache.
# cache: true
# cache_ttl: 24h

# Files to leave out of the review (glob patterns, ** matches across folders).
# Setting this replaces the defaults (lock files, minified files, vendor/).
# ignore:
#   - "**/*.lock"
#   - "testdata/**"

# Project-specific guidance for the reviewer.
# rules: |
#   - We use sqlx; flag any SQL built with string concatenation.
#   - Every exported function needs a doc comment.

# Configure or add providers. API keys are read from environment variables.
# providers:
#   claude-code:
#     model: sonnet
#     agentic: true        # let Claude read related files for context
#   copilot:
#     model: <model name>  # default "auto" lets Copilot pick per review;
#                          # pin one for consistent reviews
#   ollama:
#     model: qwen2.5-coder:14b
#   openai:
#     model: <model name>
#   openrouter:
#     type: openai
#     base_url: https://openrouter.ai/api/v1
#     api_key_env: OPENROUTER_API_KEY
#     model: <provider/model name>
`
