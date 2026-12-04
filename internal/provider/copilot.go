package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/tylerlangties/pr-scout/internal/review"
)

// Copilot runs reviews through the GitHub Copilot CLI in prompt mode, using
// whatever account `copilot` is logged in with.
type Copilot struct {
	Model   string
	Agentic bool   // let Copilot read files in the repo for context
	Dir     string // working directory, normally the repo root
	Binary  string // defaults to "copilot"
}

func (c *Copilot) Describe() string {
	d := "copilot"
	if c.Model != "" {
		d += " (" + c.Model + ")"
	}
	if c.Agentic {
		d += " · agentic"
	}
	return d
}

// WantsSchemaInPrompt is true: the Copilot CLI has no structured-output
// option, so the schema is spelled out and the JSON pulled from the reply.
func (c *Copilot) WantsSchemaInPrompt() bool { return true }

func (c *Copilot) binary() string {
	if c.Binary != "" {
		return c.Binary
	}
	return "copilot"
}

// CopilotArgs returns the flags shared by every pr-scout run of the CLI.
// The prompt goes on stdin: a diff can exceed the 128 KB limit on a single
// command-line argument.
func CopilotArgs(model string) []string {
	args := []string{
		"-s", // no session statistics on stdout
		"--output-format", "json",
		"--no-ask-user",          // never wait for input
		"--disable-builtin-mcps", // no GitHub API access needed
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	return args
}

func (c *Copilot) Review(ctx context.Context, req review.Request) (*review.Result, error) {
	if _, err := exec.LookPath(c.binary()); err != nil {
		return nil, errors.New("the copilot CLI was not found on PATH; install it with `npm install -g @github/copilot` or pick another provider")
	}
	prompt := req.Prompt
	args := CopilotArgs(c.Model)
	if c.Agentic {
		// Reading is allowed by default; make sure nothing else is.
		args = append(args, "--deny-tool=shell", "--deny-tool=write")
		prompt += "\nYou may read files in the repository for context, but review only the changes in the diff. Do not modify anything.\n"
	} else {
		args = append(args, "--available-tools=")
	}

	run, err := RunCopilot(ctx, c.binary(), c.Dir, args, prompt)
	if err != nil {
		return nil, err
	}
	res, err := review.Parse(run.Answer)
	if err != nil {
		return nil, fmt.Errorf("copilot: %w", err)
	}
	res.Usage = run.Usage
	return res, nil
}

// CopilotRun is the outcome of one Copilot CLI call.
type CopilotRun struct {
	Answer string
	Usage  *review.Usage
}

// RunCopilot runs the Copilot CLI with prompt on stdin and reads its JSONL
// event stream. It is shared with the fix flow.
func RunCopilot(ctx context.Context, bin, dir string, args []string, prompt string) (*CopilotRun, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	run, streamErr := parseCopilotStream(&out)
	if streamErr != nil {
		return nil, fmt.Errorf("copilot: %w", streamErr)
	}
	if runErr != nil || run.Answer == "" {
		msg := strings.TrimSpace(errb.String())
		if msg == "" && runErr != nil {
			msg = runErr.Error()
		}
		if msg == "" {
			msg = "no answer in output"
		}
		return nil, fmt.Errorf("copilot: %s", msg)
	}
	return run, nil
}

// copilotEvent is one line of `copilot --output-format json`.
type copilotEvent struct {
	Type     string `json:"type"`
	ExitCode *int   `json:"exitCode"`
	Data     struct {
		Content      string `json:"content"`
		Phase        string `json:"phase"`
		Model        string `json:"model"`
		Message      string `json:"message"`
		OutputTokens int    `json:"outputTokens"`
	} `json:"data"`
	Usage struct {
		PremiumRequests float64 `json:"premiumRequests"`
	} `json:"usage"`
}

// parseCopilotStream picks the final answer, the model and usage out of the
// event stream. A session.error event becomes the returned error.
func parseCopilotStream(r io.Reader) (*CopilotRun, error) {
	run := &CopilotRun{Usage: &review.Usage{}}
	var lastMessage string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var ev copilotEvent
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch ev.Type {
		case "assistant.message":
			if ev.Data.Content != "" {
				lastMessage = ev.Data.Content
				if ev.Data.Phase == "final_answer" {
					run.Answer = ev.Data.Content
				}
			}
			if ev.Data.Model != "" {
				run.Usage.Model = ev.Data.Model
			}
			run.Usage.OutputTokens += ev.Data.OutputTokens
		case "session.error":
			return nil, errors.New(ev.Data.Message)
		case "result":
			run.Usage.PremiumRequests = ev.Usage.PremiumRequests
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if run.Answer == "" {
		run.Answer = lastMessage // older CLIs may not tag the final phase
	}
	return run, nil
}
