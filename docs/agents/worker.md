# worker

Subagent definition for routine delegated work. Source: [`.claude/agents/worker.md`](../../.claude/agents/worker.md).

- **Model:** `claude-sonnet-5-5`, **effort:** `medium`.
- **Used for:** web research and fact gathering, file and log sweeps, summarising, transcripts, data extraction, routine edits.
- **Not used for:** refactoring, code review, architecture, deep analysis. Those run as `general-purpose` with an explicit `model: "opus"` on the Agent call.
- **Tools:** inherits all tools of the main session.

## Why medium effort

Artificial Analysis (accessed 2026-10-11) lists Sonnet 5.5 at medium as roughly half the cost per task of Sonnet 5.5 at high ($0.48 vs $0.88) for a moderate quality drop (Intelligence Index 41 vs 47). Routine sweeps and extraction need little reasoning depth. Web research saves less than the table suggests, because most of its tokens are fetched page content, which effort does not reduce.

## Resolution rules

Per the Claude Code subagent docs: an explicit `model` on the Agent call beats the definition's `model`, which beats `CLAUDE_CODE_SUBAGENT_MODEL` (see [configuration.md](../configuration.md)). The definition's `effort` overrides the session effort; a subagent without `effort` inherits the main session's level. `CLAUDE_CODE_EFFORT_LEVEL`, if set, overrides both.
