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

**Interactive `/exit` (session C, 9 Dec 2026, 22:41 local)**

- `claude` in a plain terminal at the worktree root, `say hi in five words`, then `/exit`.
- `Stop` at 22:41:01 (transcript readable, 35 lines, `permission_mode: default`), then `SessionEnd` at 22:41:12 with `reason: prompt_input_exit` (transcript readable, 51 lines). Same `session_id`.
- `SessionEnd` fields are the same as in session B, plus `scratchpad_dir`.
- Unlike Codex, Claude Code loads the repo's `.claude/settings.json` hooks inside a linked worktree.

**Not tested yet**

- `SessionEnd` from `/clear` and `/resume`.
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
- Trusting the project and then the hooks is a person's step. It is step 1 of `docs/archive/M0-runbook.md`.

### Interactive run by hand (9 Dec 2026, 22:39 local)

**1. A linked git worktree does not load its own `.codex/hooks.json`.**
- The project was trusted, and Codex was restarted, in the `m0-stub` worktree.
- `/hooks` still showed `SessionEnd` 0 and `Stop` 1: the one `Stop` hook is the user-level one from `~/.codex/hooks.json`, so the repo's file was not loaded.
- The main checkout is on `main`, which has no `.codex/`.
- The docs say: "In a linked Git worktree, a project layer can read hooks from the corresponding directory in the main checkout." Source: <https://learn.chatgpt.com/docs/hooks> (redirected from <https://developers.openai.com/codex/hooks>).
- Consequence for M1: in a linked worktree, `nomiso` hooks for Codex must sit in the main checkout's `.codex/`, or at user level.

**2. A plain clone of `m0-stub` (not a worktree) loads them.**
- After trusting the folder, `/hooks` showed `SessionEnd` 1 and the two repo hooks were trusted one by one (Codex stores a hash per hook in `~/.codex/config.toml`).
- Session: `say hi in five words`, then `/exit`.

**`Stop` stdin fields (Codex)**

| Field | Value or type |
|---|---|
| `session_id` | string, a UUID |
| `turn_id` | string, a UUID |
| `transcript_path` | string, a path under `~/.codex/sessions/` |
| `cwd` | string |
| `hook_event_name` | `Stop` |
| `model` | string, the model name |
| `permission_mode` | `default` |
| `stop_hook_active` | `false` |
| `last_assistant_message` | string with the full final reply |

- The transcript was readable at `Stop` (19 lines).
- No `prompt_id`, `effort` or `background_tasks`, unlike Claude Code; `turn_id` and `model` are Codex-only.

**3. `/exit` does not end a Codex session at once.**
- Codex 0.171.0 printed: "Disconnected from this task. Any running work continues. To reconnect, run: codex resume <id>".
- `SessionEnd` had not fired by 22:39:57, shortly after `/exit` (the last screenshot before `/exit` is 22:39:31). It fired at 22:40:37, under a minute later, for the same `session_id` and transcript.
- The docs say `SessionEnd` runs "when you archive or delete a conversation that's still open, when Codex closes normally, or after a conversation has been idle and isn't open in any connected client for 30 minutes".

**`SessionEnd` stdin fields (Codex)**

| Field | Value or type |
|---|---|
| `session_id` | string, same as `Stop` |
| `transcript_path` | string, same as `Stop` |
| `cwd` | string |
| `hook_event_name` | `SessionEnd` |
| `reason` | `other` (the docs say it is always `other`) |

- The transcript was readable at `SessionEnd` (20 lines; one more than at `Stop`).
- Consequence for M1: for Codex, capture on `Stop`, which fires at once with the final reply. Treat `SessionEnd` as late and optional: it came within about a minute of `/exit` here, and the docs allow up to 30 minutes, or never while the conversation stays open somewhere.
