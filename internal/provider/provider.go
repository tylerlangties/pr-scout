// Package provider connects pr-scout to LLM backends.
package provider

import (
	"context"
	"fmt"
	"os"

	"github.com/tylerlangties/pr-scout/internal/config"
	"github.com/tylerlangties/pr-scout/internal/review"
)

// Provider runs a review prompt against one backend.
type Provider interface {
	// Describe names the backend and model for status output.
	Describe() string
	// WantsSchemaInPrompt reports whether the output schema must be spelled
	// out in the prompt because the backend cannot enforce it.
	WantsSchemaInPrompt() bool
	// Review sends the request and returns the parsed result.
	Review(ctx context.Context, req review.Request) (*review.Result, error)
}

const defaultMaxTokens = 8192

// New builds the provider named name from cfg.
func New(name string, p config.Provider, workDir string) (Provider, error) {
	maxTokens := p.MaxTokens
	if maxTokens == 0 {
		maxTokens = defaultMaxTokens
	}
	switch p.Type {
	case "claude-code":
		return &ClaudeCode{Model: p.Model, Agentic: p.Agentic, Dir: workDir}, nil
	case "copilot":
		return &Copilot{Model: p.Model, Agentic: p.Agentic, Dir: workDir}, nil
	case "anthropic":
		key, err := apiKey(name, p, true)
		if err != nil {
			return nil, err
		}
		if p.Model == "" {
			return nil, fmt.Errorf("provider %q: set a model", name)
		}
		base := p.BaseURL
		if base == "" {
			base = "https://api.anthropic.com"
		}
		return &Anthropic{BaseURL: base, APIKey: key, Model: p.Model, MaxTokens: maxTokens}, nil
	case "openai":
		// Local servers usually need no key, so a missing one is fine.
		key, err := apiKey(name, p, false)
		if err != nil {
			return nil, err
		}
		if p.Model == "" {
			return nil, fmt.Errorf("provider %q: set a model, e.g. in .prscout.yml:\n  providers:\n    %s:\n      model: <model name>", name, name)
		}
		if p.BaseURL == "" {
			return nil, fmt.Errorf("provider %q: set base_url", name)
		}
		return &OpenAI{Name: name, BaseURL: p.BaseURL, APIKey: key, Model: p.Model, MaxTokens: maxTokens}, nil
	default:
		return nil, fmt.Errorf("provider %q: unknown type %q (use claude-code, copilot, anthropic or openai)", name, p.Type)
	}
}

func apiKey(name string, p config.Provider, required bool) (string, error) {
	if p.APIKeyEnv == "" {
		if required {
			return "", fmt.Errorf("provider %q: set api_key_env", name)
		}
		return "", nil
	}
	key := os.Getenv(p.APIKeyEnv)
	if key == "" && required {
		return "", fmt.Errorf("provider %q: environment variable %s is not set", name, p.APIKeyEnv)
	}
	return key, nil
}
