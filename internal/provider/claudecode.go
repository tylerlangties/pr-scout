package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/tylerlangties/pr-scout/internal/review"
)

// ClaudeCode runs reviews through the Claude Code CLI in print mode, so it
// uses whatever account `claude` is already logged in with.
type ClaudeCode struct {
	Model   string
	Agentic bool   // allow read-only tools to explore the repo
	Dir     string // working directory, normally the repo root
	Binary  string // defaults to "claude"
}

func (c *ClaudeCode) Describe() string {
	d := "claude-code"
	if c.Model != "" {
		d += " (" + c.Model + ")"
	}
	if c.Agentic {
		d += " · agentic"
	}
	return d
}

func (c *ClaudeCode) WantsSchemaInPrompt() bool { return false }

// cliResult is the subset of `claude -p --output-format json` we use.
type cliResult struct {
	IsError          bool            `json:"is_error"`
	Subtype          string          `json:"subtype"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	Usage            struct {
		InputTokens         int `json:"input_tokens"`
		CacheCreationTokens int `json:"cache_creation_input_tokens"`
		CacheReadTokens     int `json:"cache_read_input_tokens"`
		OutputTokens        int `json:"output_tokens"`
	} `json:"usage"`
	ModelUsage map[string]json.RawMessage `json:"modelUsage"`
}

func (r *cliResult) usage() *review.Usage {
	u := &review.Usage{
		InputTokens:  r.Usage.InputTokens + r.Usage.CacheCreationTokens + r.Usage.CacheReadTokens,
		OutputTokens: r.Usage.OutputTokens,
	}
	for m := range r.ModelUsage {
		u.Model = m // normally one model per run
	}
	return u
}

func (c *ClaudeCode) Review(ctx context.Context, req review.Request) (*review.Result, error) {
	prompt := req.Prompt
	bin := c.Binary
	if bin == "" {
		bin = "claude"
	}
	if _, err := exec.LookPath(bin); err != nil {
		return nil, errors.New("the claude CLI was not found on PATH; install Claude Code or pick another provider")
	}

	tools := ""
	if c.Agentic {
		tools = "Read,Grep,Glob"
		prompt += "\nYou may read files in the repository for context, but review only the changes in the diff.\n"
	}
	args := []string{
		"-p",
		"--output-format", "json",
		"--json-schema", req.Schema,
		"--tools", tools,
		"--no-session-persistence",
	}
	if c.Model != "" {
		args = append(args, "--model", c.Model)
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = c.Dir
	cmd.Stdin = strings.NewReader(prompt)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	var res cliResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if runErr != nil {
			return nil, fmt.Errorf("claude failed: %v: %s", runErr, msg)
		}
		return nil, fmt.Errorf("unexpected output from claude: %s", msg)
	}
	if res.IsError {
		return nil, fmt.Errorf("claude reported an error (%s): %s", res.Subtype, res.Result)
	}
	text := res.Result
	if len(res.StructuredOutput) > 0 && string(res.StructuredOutput) != "null" {
		text = string(res.StructuredOutput)
	}
	r, err := review.Parse(text)
	if err != nil {
		return nil, err
	}
	r.Usage = res.usage()
	return r, nil
}
