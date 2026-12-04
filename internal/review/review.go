// Package review defines what a review produces and how it is asked for.
package review

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Severity ranks a finding.
type Severity string

const (
	High   Severity = "high"
	Medium Severity = "medium"
	Low    Severity = "low"
)

// Rank orders severities; higher is worse. Unknown values rank as low.
func (s Severity) Rank() int {
	switch s {
	case High:
		return 3
	case Medium:
		return 2
	default:
		return 1
	}
}

// Finding is one issue the reviewer raised.
type Finding struct {
	Severity   Severity `json:"severity"`
	File       string   `json:"file"`
	Line       int      `json:"line"`
	Title      string   `json:"title"`
	Detail     string   `json:"detail"`
	Suggestion string   `json:"suggestion,omitempty"`
	// Source is empty for model findings and names the local check
	// otherwise, e.g. "secret-scan".
	Source string `json:"source,omitempty"`
}

// PR is a drafted pull request description.
type PR struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// Result is the full review.
type Result struct {
	Summary  string    `json:"summary"`
	Findings []Finding `json:"findings"`
	// PR is filled only when a description was requested.
	PR *PR `json:"pr,omitempty"`
	// Usage is what the review cost, when the provider reports it.
	Usage *Usage `json:"usage,omitempty"`
}

// Usage describes what one model call consumed.
type Usage struct {
	// Model is the model that answered, which can differ from the one
	// configured (e.g. Copilot's "auto" picks one per request).
	Model string `json:"model,omitempty"`
	// PremiumRequests is GitHub Copilot's request count for the call.
	PremiumRequests float64 `json:"premium_requests,omitempty"`
	InputTokens     int     `json:"input_tokens,omitempty"`
	OutputTokens    int     `json:"output_tokens,omitempty"`
}

// String renders usage for the report, e.g. "gpt-6-luna · 1 premium request".
func (u *Usage) String() string {
	if u == nil {
		return ""
	}
	var parts []string
	if u.Model != "" {
		parts = append(parts, u.Model)
	}
	if u.PremiumRequests > 0 {
		n := strconv.FormatFloat(u.PremiumRequests, 'f', -1, 64)
		unit := "premium requests"
		if u.PremiumRequests == 1 {
			unit = "premium request"
		}
		parts = append(parts, n+" "+unit)
	}
	switch {
	case u.InputTokens > 0:
		parts = append(parts, fmt.Sprintf("%s in / %s out tokens", compact(u.InputTokens), compact(u.OutputTokens)))
	case u.OutputTokens > 0: // Copilot reports output tokens only
		parts = append(parts, compact(u.OutputTokens)+" output tokens")
	}
	return strings.Join(parts, " · ")
}

func compact(n int) string {
	if n >= 1000 {
		return strconv.FormatFloat(float64(n)/1000, 'f', 1, 64) + "k"
	}
	return strconv.Itoa(n)
}

// Sort orders findings worst first, then by file and line.
func (r *Result) Sort() {
	sort.SliceStable(r.Findings, func(i, j int) bool {
		a, b := r.Findings[i], r.Findings[j]
		if a.Severity.Rank() != b.Severity.Rank() {
			return a.Severity.Rank() > b.Severity.Rank()
		}
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
}

// Blocking returns the findings at or above the failOn threshold
// ("high", "medium", "low"; "none" blocks nothing).
func (r *Result) Blocking(failOn string) []Finding {
	if failOn == "none" || failOn == "" {
		return nil
	}
	min := Severity(failOn).Rank()
	var out []Finding
	for _, f := range r.Findings {
		if f.Severity.Rank() >= min {
			out = append(out, f)
		}
	}
	return out
}

// Request is what a provider sends to the model.
type Request struct {
	Prompt string
	// Schema is the JSON Schema the reply must match.
	Schema string
}

const findingsSchema = `{
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "severity": {"type": "string", "enum": ["high", "medium", "low"]},
          "file": {"type": "string"},
          "line": {"type": "integer", "description": "Line number in the new file, from the diff gutter. 0 if not tied to a line."},
          "title": {"type": "string", "description": "Short statement of the problem."},
          "detail": {"type": "string", "description": "Why it is a problem and when it bites, in 1-3 sentences."},
          "suggestion": {"type": "string", "description": "Concrete fix, if there is one."}
        },
        "required": ["severity", "file", "line", "title", "detail"]
      }
    }`

const prSchema = `{
      "type": "object",
      "description": "Pull request description for these changes.",
      "properties": {
        "title": {"type": "string", "description": "Imperative, under 70 characters, no trailing period."},
        "body": {"type": "string", "description": "Markdown: a short summary paragraph, then a '## Changes' bullet list. Mention notable risks or follow-ups. No review findings."}
      },
      "required": ["title", "body"]
    }`

// SchemaFor returns the JSON Schema of Result. withPR adds the required
// pull request description.
func SchemaFor(withPR bool) string {
	props := `
    "summary": {"type": "string", "description": "One or two sentences on the overall change and its risk."},
    "findings": ` + findingsSchema
	required := `"summary", "findings"`
	if withPR {
		props += `,
    "pr": ` + prSchema
		required += `, "pr"`
	}
	return `{
  "type": "object",
  "properties": {` + props + `
  },
  "required": [` + required + `]
}`
}

// Parse decodes a Result from model output. It tolerates prose or markdown
// fences around the JSON, which smaller local models often add.
func Parse(text string) (*Result, error) {
	js, err := extractJSON(text)
	if err != nil {
		return nil, err
	}
	var r Result
	if err := json.Unmarshal([]byte(js), &r); err != nil {
		return nil, fmt.Errorf("model returned invalid JSON: %w", err)
	}
	for i := range r.Findings {
		f := &r.Findings[i]
		f.Severity = Severity(strings.ToLower(strings.TrimSpace(string(f.Severity))))
		if f.Severity != High && f.Severity != Medium {
			f.Severity = Low
		}
	}
	r.Sort()
	return &r, nil
}

func extractJSON(text string) (string, error) {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "{") && json.Valid([]byte(text)) {
		return text, nil
	}
	// Take the outermost {...} span and check it parses.
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return "", errors.New("model did not return a JSON review")
	}
	js := text[start : end+1]
	if !json.Valid([]byte(js)) {
		return "", errors.New("model returned malformed JSON")
	}
	return js, nil
}
