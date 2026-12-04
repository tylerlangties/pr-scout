package review

import (
	"fmt"
	"strings"
)

// Input is everything the prompt is built from.
type Input struct {
	Diff         string   // annotated diff
	Commits      []string // commit subjects, oldest first
	Rules        string   // project guidance from config
	DroppedFiles []string // files left out because the diff was too large
	JSONInPrompt bool     // describe the output schema in the prompt
	// Dismissed lists findings the user marked as not an issue before,
	// one line each, so the model doesn't raise them again.
	Dismissed []string
	// WantPR asks for a pull request title and body as well.
	WantPR bool
	// Redacted is true when secrets were masked out of the diff.
	Redacted bool
}

const instructions = `You are a senior engineer reviewing a branch before it is pushed and opened as a pull request. Review the diff below the way a careful, pragmatic teammate would.

Focus on problems that matter:
- Bugs and logic errors, including edge cases (nil/empty values, off-by-one, error paths)
- Security issues (injection, secrets in code, missing authorization, unsafe input handling)
- Concurrency problems, resource leaks, data loss
- Breaking changes to APIs, configs or data formats
- Clear performance problems
- Missing handling that the surrounding code shows is expected

Do not report:
- Formatting or style preferences, unless the project rules ask for them
- Issues in unchanged code, unless the change makes them worse
- Speculation you cannot tie to the diff. If unsure, leave it out or rate it low.

Severity:
- high: likely to cause incorrect behavior, a security hole or data loss. Should not be pushed.
- medium: a real problem worth fixing in this PR.
- low: a minor improvement or a risk worth a second look.

Lines in the diff are prefixed with their line number in the new file ("  42 | +code"). Use that number for "line". Removed lines have no number.
It is fine, and common, to return no findings. Never invent problems to fill the list.`

// Build assembles the review prompt.
func Build(in Input) string {
	var b strings.Builder
	b.WriteString(instructions)
	b.WriteString("\n\n")

	if r := strings.TrimSpace(in.Rules); r != "" {
		b.WriteString("## Project rules\n")
		b.WriteString(r)
		b.WriteString("\n\n")
	}
	if len(in.Commits) > 0 {
		b.WriteString("## Commits\n")
		for _, c := range in.Commits {
			fmt.Fprintf(&b, "- %s\n", c)
		}
		b.WriteString("\n")
	}
	if len(in.Dismissed) > 0 {
		b.WriteString("## Previously dismissed\nThe author marked these as not an issue. Do not raise them again unless the code around them changed in a way that makes them real:\n")
		for _, d := range in.Dismissed {
			fmt.Fprintf(&b, "- %s\n", d)
		}
		b.WriteString("\n")
	}
	if in.Redacted {
		b.WriteString("## Note\nPossible secrets were replaced with [REDACTED:...] before you received the diff. They are reported separately; don't report them again.\n\n")
	}
	if in.WantPR {
		b.WriteString("## Pull request description\nAlso write the pull request title and body (\"pr\") describing what the changes do and why, based on the diff and commit messages. Write it for teammates who will review the PR. Don't list review findings in it.\n\n")
	}
	if len(in.DroppedFiles) > 0 {
		b.WriteString("## Note\nThe diff was too large to send in full. These files were left out and are not reviewed:\n")
		for _, f := range in.DroppedFiles {
			fmt.Fprintf(&b, "- %s\n", f)
		}
		b.WriteString("\n")
	}
	if in.JSONInPrompt {
		b.WriteString("## Output\nRespond with a single JSON object and nothing else, matching this JSON Schema:\n")
		b.WriteString(SchemaFor(in.WantPR))
		b.WriteString("\n\n")
	}
	b.WriteString("## Diff\n```diff\n")
	b.WriteString(in.Diff)
	b.WriteString("\n```\n")
	return b.String()
}
