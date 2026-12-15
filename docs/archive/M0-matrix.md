# M0 compatibility matrix

Fill in during milestone M0. A row is only marked Yes or No with evidence: a log line in `m0-results/`, a screenshot, or a doc URL checked on the test date.

Test date: 9 Dec 2026 (Tushar's solo pilot; Akshay and Akhil not run yet)  ·  Claude plans: Tushar Ultra  ·  ChatGPT plans: Tushar Pro

## Provider capabilities

| # | Capability | Docs said (8 Dec 2026) | Result | Evidence |
|---|---|---|---|---|
| 1 | Claude web/desktop: custom connector, read and write tools | Supported | Yes for Tushar (Ultra, web). Both tools listed; `sync_research` called twice and saved. `search_brain` listed, not called yet | `m0-results/checklist.md`; `raw/calls.jsonl` 15:15 and 16:27 UTC |
| 2 | Claude: OAuth handshake completes against our server | OAuth, request headers or none | Yes for Tushar: registration, sign-in, token with `resource` matching; after the 1-hour token expired, Claude refreshed it by itself | `raw/oauth.jsonl` 15:13 to 15:14 and `refresh_token` 16:27 UTC |
| 3 | Claude: asks for confirmation before a write tool | Unknown | Both tools default to "Needs approval". No prompt in Auto mode, which the settings page says may act without asking; Manual mode untested | `m0-results/checklist.md` |
| 4 | Claude mobile: connector usable | Same infrastructure per docs | | |
| 5 | ChatGPT web: custom connector in developer mode | Supported | Yes on Pro (Tushar): chatgpt.com/plugins, "Add custom MCP server", created as a plugin. Plus untested | `m0-results/checklist.md` |
| 6 | ChatGPT web: write tool works on our plans | Sources conflict | Yes on Pro (Tushar): one `sync_research` call, saved. Plus untested | `raw/calls.jsonl` 17:15 UTC |
| 7 | ChatGPT: OAuth handshake completes against our server | OAuth, none or mixed | Yes for Tushar: registration, sign-in, token with `resource` matching. Refresh not seen yet | `raw/oauth.jsonl` 17:13 to 17:14 UTC |
| 8 | ChatGPT: asks for confirmation before a write tool | Yes per docs | Yes: "Allow ChatGPT to use Nomiso M0?" (Always allow, Deny, Allow once) | `m0-results/checklist.md` |
| 9 | ChatGPT mobile: connector usable | Developer mode is web only per docs | | |
| 10 | Assistant can sync findings from earlier chats today (Claude) | Unknown | | |
| 11 | Assistant can sync findings from earlier chats today (ChatGPT) | Unknown | | |
| 12 | Claude Code Stop hook: stdin fields, transcript readable | Supported | Yes: fields as documented plus `last_assistant_message`. Transcript readable, and it already held the final reply | `m0-results/hooks.md` (4 Stop events, 2.1.332, 9 Dec 2026) |
| 13 | Claude Code SessionEnd hook: transcript readable | Bug reports say it can be missing | Yes: `reason: other` for `-p`, `prompt_input_exit` for an interactive `/exit`. Transcript readable both times | `m0-results/hooks.md` (2 SessionEnd events, 9 Dec 2026) |
| 14 | Codex hooks: config format, stdin fields, transcript readable | Supported, fields unconfirmed | Yes in a plain clone (0.171.0): `Stop` fires at once with the transcript readable; `SessionEnd` (`reason: other`) came under a minute after `/exit`, which only disconnects. In the linked worktree the repo hooks did not load; the docs say a worktree reads them from the main checkout | `m0-results/hooks.md` |
| 15 | Go MCP SDK: Streamable HTTP, tool annotations, auth helpers | Unverified | Yes (v1.9.1). Resource-server auth helpers only, no authorization server | `docs/archive/M0-notes.md` §1, `go doc` on v1.9.1, 9 Dec 2026 |
| 16 | modernc.org/sqlite: FTS5 available | Unverified | Yes (v1.64.0) | `m0/fts5/fts5_test.go` passes in `make check`, 9 Dec 2026 |

## Sync reliability (10 requests each)

A request counts as correct when the assistant called `sync_research` once, with sensible entries, attributed to the right person.

| Person | Tool | Correct / 10 | Median seconds to share | Notes |
|---|---|---|---|---|
| Tushar | Claude | | | |
| Tushar | ChatGPT | | | |
| Akshay | Claude | | | |
| Akshay | ChatGPT | | | |
| Akhil | Claude | | | |
| Akhil | ChatGPT | | | |

## Paste route (5 real chats each, extraction prompt run by hand)

| Person | Chats tried | Useful entries extracted | Wrong or personal items proposed | Seconds per chat |
|---|---|---|---|---|
| Tushar | | | | |
| Akshay | | | | |
| Akhil | | | | |

## Gate (PRD section 17)

Proceed to M1 if every founder has at least one route that works at least 8 times out of 10 and takes under 30 seconds.

| Person | Best route | Passes? |
|---|---|---|
| Tushar | | |
| Akshay | | |
| Akhil | | |

Decision: gate not evaluated yet (needs all three founders). Tushar decided on 9 Dec 2026 to proceed to M1 to M3 and run the founder tests later; see `docs/archive/M0-report.md`, Recommendation.
