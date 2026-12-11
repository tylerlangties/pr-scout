# pr-scout

**An LLM code review that runs before you push.** pr-scout installs a git `pre-push` hook. When you push, it sends the commits you're about to push to the model of your choice: Claude, OpenAI, a local model in Ollama or LM Studio, or any OpenAI-compatible API. It shows the findings right in your terminal, so you catch the bug before your reviewer does.

```
$ git push -u origin feature
🔍 pr-scout · reviewing 1 commit, 1 file (+15 −1) vs origin/main · claude-code
⠼ Reviewing… (9s)

  Adds a token cache to Check and a LoadSecret helper. The cache introduces
  a data race and an auth bypass. Should not be pushed as is.

  ✖ HIGH  auth.go:10  Data race on a shared map: the process can crash
              Each successful call starts a goroutine that writes to `cache` while
              other callers read it, which is a fatal error in Go.
              → Protect it with a sync.RWMutex, or drop the cache.

  ✖ HIGH  auth.go:13  Cached tokens stay valid after the secret changes
              ...

  3 high · 0 medium · 0 low  (14s)
✖ 3 finding(s) at or above "high". Push aborted.
  Fix them, or push anyway with: git push --no-verify
```

## Features

- **Reviews exactly what you push.** It reads the refs git sends to the hook, so a branch you've pushed before is compared with its remote tip, and a new branch with the default branch it will be merged into, like the PR diff.
- **Works with any model.** It uses GitHub Copilot or Claude Code (your existing login, no API key), the Anthropic API, or anything that speaks the OpenAI API: OpenAI, Gemini, OpenRouter, Groq, Ollama, LM Studio, vLLM or llama.cpp.
- **Shows what each review costs**: the model that answered, Copilot premium requests, and tokens.
- **Doesn't pay twice for the same diff.** A retried push, or a push to a second remote, reuses the review of an identical diff instead of asking the model again.
- **Fix it right there.** When a push is blocked you can have Claude or Copilot fix the findings, dismiss false positives, or push anyway, without leaving the terminal.
- **Catches secrets before they leave your machine.** A local scan finds API keys, tokens and private keys in the lines you added, masks them before anything is sent to a model, and blocks the push.
- **Learns your false positives.** Dismiss a finding once and it isn't raised again for the same code. A `prscout:ignore` comment silences a single line.
- **Drafts your PR** (optional). When you push a new branch, you get a PR title and description plus a ready-to-run `gh pr create` command.
- **Advisory by default.** Model findings only block a push when you set `fail_on`. If the model is down or slow, the push goes through (`on_error: allow`).
- **Accurate line numbers.** The diff is annotated with new-file line numbers before it is sent, so findings point to the right line.
- **Configurable for each repo and person.** Teams commit review rules in `.prscout.yml`, and each developer picks their own model in `~/.config/prscout/config.yml`.
- **Desktop notification** when a slow review finishes, in case you switched windows (Linux and macOS).
- **JSON output** for CI and scripts: `prscout review --json`.
- **A single static binary** with no runtime dependencies.

## Install

```sh
brew install tylerlangties/tap/prscout                       # macOS and Linux
go install github.com/tylerlangties/pr-scout/cmd/prscout@latest  # anywhere with Go
```

Or download a binary from the [releases page](https://github.com/tylerlangties/pr-scout/releases).

> **macOS:** release binaries aren't signed yet. If macOS blocks `prscout`, run `xattr -d com.apple.quarantine "$(which prscout)"`.

Then, in any repository:

```sh
prscout install       # adds .git/hooks/pre-push
prscout init          # optional: writes a starter .prscout.yml
```

If someone clones a repo that uses the hook but doesn't have `prscout` installed, the hook skips itself. It never breaks their push.

## Usage

| | |
|---|---|
| `git push` | Reviews the commits being pushed |
| `prscout review` | Reviews the current branch against its upstream (or `origin`'s default branch) |
| `prscout review --base main` | Reviews against a specific ref |
| `prscout review --staged` | Reviews staged changes before you commit |
| `prscout review --json` | Prints the result as JSON on stdout (see below) |
| `prscout review --provider ollama` | Uses a different provider for one run |
| `PRSCOUT_PROVIDER=ollama git push` | The same, during a push |
| `prscout review --pr` | Also drafts a PR title and description (compared with the default branch) |
| `prscout dismissed` | Lists findings you dismissed (`--clear` forgets them) |
| `prscout review --no-cache` | Reviews again even if this diff was reviewed before |
| `PRSCOUT_NO_CACHE=1 git push` | The same, during a push |
| `prscout cache` | Shows cached reviews (`--clear` removes them) |
| `PRSCOUT_SKIP=1 git push` | Skips the review once (`git push --no-verify` also works) |
| `prscout uninstall` | Removes the hook and restores any hook it replaced |

`prscout review` exits with `0` when it passes, `1` when findings meet `fail_on`, and `2` when the review itself fails, so you can also use it in CI.

### When a push is blocked

In a terminal, pr-scout asks what to do:

```
? Push blocked (2). [f]ix with Claude · [d]ismiss · [p]ush anyway · [a]bort:
```

- **Fix with Claude / Copilot:** the agent edits the working tree to fix the blocking findings, skipping any it judges to be wrong. It then shows what changed and stops the push so you can review the changes, commit them and push again. It uses the agent that did the review, otherwise whichever of `claude` or `copilot` is installed (set `fix` to choose), and needs the pushed commit checked out. Claude is told never to add `prscout:ignore` comments, and you get a warning if a fix adds one anyway.
- **Dismiss:** pick findings by number. They're remembered in `.git/prscout/dismissed.json`, which is personal and never committed. A dismissed finding isn't raised again for the same file and line of code, even if the line moves. If nothing left is blocking, the push continues.
- **Push anyway / abort:** Enter aborts.

Without a terminal (CI, GUI git clients) or with `interactive: false`, a blocked push just stops.

### Secrets

Before anything is sent to a model, pr-scout scans the lines you added for private keys, AWS, GitHub, GitLab, Slack, Stripe, Google, Anthropic and OpenAI keys, JWTs, passwords in URLs, and high-entropy values assigned to names like `password` or `api_key`. Matches are reported as high-severity `[secret-scan]` findings and replaced with `[REDACTED:…]` in the diff the model sees.

- `secrets: block` (default) stops the push regardless of `fail_on`. Use `warn` to only report, or `off`.
- For test fixtures or false alarms, put `prscout:ignore` in a comment on the line or the line above. This works for model findings too.

### PR drafts

With `pr_description: true`, pushing a **new** branch also produces a PR title and description from the diff and commit messages, in the same model call as the review. Once the push goes ahead, it's printed and saved to `.git/prscout/pr-<branch>.md`, with a ready-to-run command:

```
gh pr create --title 'Add user email lookup to Store' --body-file .git/prscout/pr-user-lookup.md --base main
```

### Review cache

When the exact same diff is reviewed again with the same provider, model, rules and commit messages, pr-scout reuses the earlier answer instead of calling the model. This happens when a push fails after the review (network, auth, a rejected push), when you dismiss a finding and push again, or when you push the same commits to a second remote. On Copilot, each of those would otherwise cost another request.

```
♻ Reusing the review from 12m ago (gpt-6-luna · same diff, saved 1 premium request)
  For a fresh review: PRSCOUT_NO_CACHE=1 git push
```

- A cached review is always labelled, and dismissals and `prscout:ignore` still apply to it. Changing `fail_on` or `secrets` doesn't trigger a new review, since they only decide what to do with the result.
- Any change to the diff, such as after a fix, means a fresh review.
- Models can miss things, and a cached review repeats whatever the first one missed. For a second opinion, a different model is usually better than asking the same one again: `prscout review --provider claude-code` reviews with another provider, and the cache doesn't get in the way because it is keyed by provider and model.
- Reviews are kept in `.git/prscout/cache/` for `cache_ttl` (24 hours by default), at most 50 of them. Failed reviews are never cached. Turn it off with `cache: false`.

### JSON output

`--json` writes one object to stdout. Progress and errors still go to stderr.

```json
{
  "status": "blocked",
  "provider": "claude-code",
  "against": "origin/main",
  "base": "b460a7a…",
  "head": "061995e…",
  "commits": 2,
  "files": ["auth.go"],
  "fail_on": "high",
  "elapsed_ms": 14516,
  "summary": "Adds a token cache that introduces a data race and an auth bypass.",
  "findings": [
    {"severity": "high", "file": "auth.go", "line": 10, "title": "Unsynchronized map access", "detail": "…", "suggestion": "…"}
  ],
  "blocking": 1,
  "hidden": 0,
  "usage": {"model": "claude-sonnet-5-5", "input_tokens": 3120, "output_tokens": 640},
  "cached": false
}
```

`status` is `pass`, `blocked`, `error` (with an `error` field) or `skipped` (nothing to review). `hidden` counts findings dropped because they were dismissed or marked `prscout:ignore`. `cached` is `true` when the review was reused, with `cached_at` giving when it originally ran (and no `usage`, since nothing was spent). Secret-scan findings have `"source": "secret-scan"`, and `--pr` adds a `pr` object with `title` and `body`. For example, to list high-severity findings:

```sh
prscout review --json | jq -r '.findings[] | select(.severity=="high") | "\(.file):\(.line) \(.title)"'
```

## Providers

| Name | Type | Setup |
|---|---|---|
| `claude-code` *(default)* | `claude-code` | Install [Claude Code](https://claude.com/claude-code) and sign in. No API key needed. |
| `copilot` | `copilot` | Install the [GitHub Copilot CLI](https://docs.github.com/en/copilot/reference/copilot-cli-reference/cli-programmatic-reference) and sign in. Uses your Copilot seat. See [GitHub Copilot](#github-copilot). |
| `anthropic` | `anthropic` | `export ANTHROPIC_API_KEY=...` |
| `openai` | `openai` | `export OPENAI_API_KEY=...` and set `model` |
| `ollama` | `openai` | Run `ollama serve` and set `model` (e.g. `qwen2.5-coder:14b`) |
| `lmstudio` | `openai` | Start LM Studio's server and set `model` |

Add your own by giving it a name and a type:

```yaml
providers:
  openrouter:
    type: openai
    base_url: https://openrouter.ai/api/v1
    api_key_env: OPENROUTER_API_KEY
    model: <model name>
```

API keys are always read from environment variables, never from config files.

For `claude-code` and `copilot`, `agentic: true` lets the agent read other files in the repo (read-only: `Read`, `Grep`, `Glob`) to understand the change. This is slower, but it catches issues that span several files.

### GitHub Copilot

If your team has Copilot, everyone can use pr-scout with their existing Copilot login:

```sh
npm install -g @github/copilot   # then run `copilot` once to sign in
```

```yaml
# .prscout.yml or ~/.config/prscout/config.yml
provider: copilot
providers:
  copilot:
    model: <model name>   # optional; see below
```

- **Cost:** each review is one Copilot request, and **[f]ix with Copilot** is another. Re-reviewing an identical diff is free: it comes from the [review cache](#review-cache). Plans on usage-based billing are charged by tokens, so a bigger diff costs more. pr-scout prints what each review used, for example `(18s · gpt-6-luna · 1 premium request · 719 output tokens)`. To save requests, review on push only (the default), keep `max_diff_bytes` modest, and extend `ignore` to cover generated files.
- **Model:** without `model`, Copilot picks one for each request from those your plan allows, so review quality can vary from push to push. For consistent reviews, set a capable model your organization has enabled. If the model isn't available, Copilot's error is shown and the push continues (with `on_error: allow`).
- **Safety:** reviews run with all tools turned off (`--available-tools=`) and without Copilot's built-in GitHub MCP servers. The model only sees the diff. Fixes may edit files, but shell commands are denied (`--deny-tool=shell`).
- **Organization policy:** on Copilot Business and Enterprise, an admin must allow the Copilot CLI.

## Configuration

Settings come from three layers, each overriding the one before:

1. Built-in defaults
2. `~/.config/prscout/config.yml`: personal settings, such as your provider
3. `.prscout.yml` in the repository: team settings, such as rules and thresholds

```yaml
provider: claude-code
fail_on: none          # high | medium | low | none (advisory)
on_error: allow        # allow | block when the review itself fails
timeout: 3m
base_branch: ""        # default: the remote's default branch
notify: true           # desktop notification for slow reviews (not in CI)
notify_after: 20s
secrets: block         # block | warn | off
interactive: true      # fix / dismiss / push-anyway menu when blocked
fix: auto              # who fixes: auto | claude-code | copilot | off
pr_description: false  # draft a PR when pushing a new branch
cache: true            # reuse the review of an identical diff
cache_ttl: 24h
max_diff_bytes: 200000 # larger diffs drop whole files, with a warning
ignore:                # replaces the defaults (lock files, minified files, vendor/)
  - "**/*.lock"
  - "testdata/**"
rules: |
  - We use sqlx; flag any SQL built with string concatenation.
  - Handlers must check the user's org before reading records.
providers:
  claude-code:
    model: sonnet
    agentic: true
```

## pre-commit framework

If your team uses [pre-commit](https://pre-commit.com), add this instead of running `prscout install`:

```yaml
repos:
  - repo: https://github.com/tylerlangties/pr-scout
    rev: v0.1.0
    hooks:
      - id: prscout
```

Then run `pre-commit install --hook-type pre-push`.

## How it works

1. Git runs the pre-push hook with the refs being pushed (`<local ref> <local sha> <remote ref> <remote sha>`).
2. pr-scout works out the review range for each branch (`merge-base(remote, local)..local`) and skips tags, deletions and pushes with no new commits.
3. It drops binary and ignored files, scans the added lines for secrets and masks any it finds, annotates the diff with line numbers, and trims it to `max_diff_bytes`.
4. If the same diff was reviewed recently with the same settings, it reuses that review. Otherwise it sends the diff, the commit messages, your rules and your past dismissals to the provider and asks for JSON that matches a schema. Claude Code and the Anthropic API enforce the schema. For OpenAI-compatible models it is described in the prompt and the JSON is pulled out of the reply.
5. It drops findings you dismissed or marked `prscout:ignore`, adds the secret-scan findings, and prints them worst first.
6. If anything blocks, it offers the fix / dismiss / push-anyway menu. Otherwise it exits non-zero to stop the push.

## Development

```sh
go test ./...
go run ./cmd/prscout review --staged
```

### Releasing

Pushing a `v*` tag (`git tag v0.1.0 && git push origin v0.1.0`) runs GoReleaser in GitHub Actions. It builds binaries for macOS, Linux and Windows and attaches them to a GitHub release.

To publish the Homebrew cask as well (one-time setup):

1. Create an empty public repo named `homebrew-tap`.
2. Create a fine-grained personal access token with **Contents: read and write** on that repo only.
3. Add it to this repo as an Actions secret named `HOMEBREW_TAP_TOKEN`.

Until the secret exists, releases skip the Homebrew step. You can try the whole pipeline locally with `goreleaser release --snapshot --clean`.

## License

MIT
