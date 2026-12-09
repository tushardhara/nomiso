# M0 hook probe results

The raw payloads are in `m0-results/raw/`, which git ignores. They hold local paths, session ids and assistant text. This file records only field names, types and whether the transcript could be read.

Probe: `scripts/hook-probe.sh`, installed by `.claude/settings.json` and `.codex/hooks.json`.

## Claude Code 2.1.332 (9 Dec 2026)

**Sessions run**

| Session | Kind | Events captured |
|---|---|---|
| A: the agent session that built M0 | Interactive (`permission_mode: auto`) | 3 × `Stop` |
| B: `claude -p --model haiku "Reply with five words: …"` | Non-interactive | 1 × `Stop`, 1 × `SessionEnd` |

**Events seen**

| Time (local) | Event | Transcript at hook time |
|---|---|---|
| 11:48:33 | Stop (A) | readable, 1408 lines |
| 11:49:36 | Stop (A) | readable, 1424 lines |
| 11:51:04 | Stop (A) | readable, 1448 lines |
| 11:52:11 | Stop (B) | readable, 38 lines |
| 11:52:11 | SessionEnd (B) | readable, 42 lines |

**`Stop` stdin fields**

| Field | Value or type |
|---|---|
| `session_id` | string, a UUID |
| `transcript_path` | string, a path under `~/.claude/projects/<project>/` |
| `cwd` | string |
| `scratchpad_dir` | string; in session A only, not in B |
| `prompt_id` | string, a UUID |
| `permission_mode` | `auto` in session A, `default` in B |
| `effort` | object: `{"level": "xhigh"}` in A, `{"level": "medium"}` in B |
| `hook_event_name` | `Stop` |
| `stop_hook_active` | `false` |
| `last_assistant_message` | string with the full final reply |
| `background_tasks` | array, empty |
| `session_crons` | array, empty |

**`SessionEnd` stdin fields**

| Field | Value or type |
|---|---|
| `session_id` | string |
| `transcript_path` | string |
| `cwd` | string |
| `prompt_id` | string |
| `hook_event_name` | `SessionEnd` |
| `reason` | `other`, for a `-p` session that ends normally |

**Is the final reply in the transcript?**

- In session B the final assistant message is line 34 of the transcript.
- `Stop` saw 38 lines, so the final reply was already there when `Stop` fired.
- `SessionEnd` saw 42 lines, because a few bookkeeping lines are added after `Stop`.
- The documented risk ("may lag") did not occur in this run.

**Not tested yet**

- An interactive `SessionEnd` from `/exit`, which should report `reason: prompt_input_exit`, plus `/clear` and `/resume`.
- How a long session behaves near the 1.5-second SessionEnd budget.

## Codex 0.171.0 (9 Dec 2026)

**Session run:** `codex exec "Reply with five words: …"` in this repo.

**Result: the repo hooks did not run.**
- Codex printed: "warning: Untrusted project-local configuration is disabled. Run `codex exec --trust` to allow project configuration and MCP servers for this and future chats in the project".
- Only the user-level hooks from `~/.codex/hooks.json` ran (SessionStart, UserPromptSubmit and Stop).
- No `hook-codex-*` payload was written.

**Why nothing more was tried:**
- `--trust` would write project trust into the user's global `~/.codex/config.toml`.
- A per-run trust override with `--dangerously-bypass-hook-trust` was refused by the agent's permission policy.
- Trusting the project and then the hooks is a person's step. It is step 1 of `docs/M0-runbook.md`.

**Still to confirm by hand:**
- Whether a linked worktree loads its own `.codex/hooks.json` or the main checkout's.
- The real stdin fields for `Stop` and `SessionEnd`.
- Whether the transcript is readable at each event.
