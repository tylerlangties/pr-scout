package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/tylerlangties/pr-scout/internal/review"
)

// postJSON sends body to url and decodes the JSON response into out.
func postJSON(ctx context.Context, url string, headers map[string]string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(raw)))
	}
	return json.Unmarshal(raw, out)
}

// Anthropic calls the Claude Messages API directly. It forces a tool call
// whose input schema is the review schema, which guarantees valid JSON.
type Anthropic struct {
	BaseURL, APIKey, Model string
	MaxTokens              int
}

func (a *Anthropic) Describe() string          { return "anthropic (" + a.Model + ")" }
func (a *Anthropic) WantsSchemaInPrompt() bool { return false }

func (a *Anthropic) Review(ctx context.Context, req review.Request) (*review.Result, error) {
	body := map[string]any{
		"model":      a.Model,
		"max_tokens": a.MaxTokens,
		"messages":   []map[string]any{{"role": "user", "content": req.Prompt}},
		"tools": []map[string]any{{
			"name":         "submit_review",
			"description":  "Submit the code review.",
			"input_schema": json.RawMessage(req.Schema),
		}},
		"tool_choice": map[string]any{"type": "tool", "name": "submit_review"},
	}
	var resp struct {
		Content []struct {
			Type  string          `json:"type"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Model      string `json:"model"`
		Usage      struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	headers := map[string]string{"x-api-key": a.APIKey, "anthropic-version": "2023-06-01"}
	if err := postJSON(ctx, strings.TrimRight(a.BaseURL, "/")+"/v1/messages", headers, body, &resp); err != nil {
		return nil, fmt.Errorf("anthropic: %w", err)
	}
	for _, c := range resp.Content {
		if c.Type == "tool_use" && c.Name == "submit_review" {
			r, err := review.Parse(string(c.Input))
			if err != nil {
				return nil, err
			}
			r.Usage = &review.Usage{Model: resp.Model, InputTokens: resp.Usage.InputTokens, OutputTokens: resp.Usage.OutputTokens}
			return r, nil
		}
	}
	return nil, fmt.Errorf("anthropic: no review in response (stop reason %q)", resp.StopReason)
}

// OpenAI calls any OpenAI-compatible chat completions API: OpenAI, Gemini's
// compatibility endpoint, OpenRouter, Groq, Ollama, LM Studio, vLLM, llama.cpp.
type OpenAI struct {
	Name, BaseURL, APIKey, Model string
	MaxTokens                    int
}

func (o *OpenAI) Describe() string { return o.Name + " (" + o.Model + ")" }

// WantsSchemaInPrompt is true because JSON-mode support varies across
// compatible servers; describing the schema in the prompt works everywhere.
func (o *OpenAI) WantsSchemaInPrompt() bool { return true }

func (o *OpenAI) Review(ctx context.Context, req review.Request) (*review.Result, error) {
	body := map[string]any{
		"model":      o.Model,
		"max_tokens": o.MaxTokens,
		"messages":   []map[string]any{{"role": "user", "content": req.Prompt}},
	}
	var resp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Model string `json:"model"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	headers := map[string]string{}
	if o.APIKey != "" {
		headers["Authorization"] = "Bearer " + o.APIKey
	}
	url := strings.TrimRight(o.BaseURL, "/") + "/chat/completions"
	if err := postJSON(ctx, url, headers, body, &resp); err != nil {
		if strings.Contains(err.Error(), "connection refused") {
			return nil, fmt.Errorf("%s: nothing is listening at %s; is the server running?", o.Name, o.BaseURL)
		}
		return nil, fmt.Errorf("%s: %w", o.Name, err)
	}
	if len(resp.Choices) == 0 {
		return nil, errors.New(o.Name + ": empty response")
	}
	ch := resp.Choices[0]
	r, err := review.Parse(ch.Message.Content)
	if err != nil && ch.FinishReason == "length" {
		return nil, fmt.Errorf("%s: response was cut off; raise max_tokens", o.Name)
	}
	if err != nil {
		return nil, err
	}
	r.Usage = &review.Usage{Model: resp.Model, InputTokens: resp.Usage.PromptTokens, OutputTokens: resp.Usage.CompletionTokens}
	return r, nil
}
