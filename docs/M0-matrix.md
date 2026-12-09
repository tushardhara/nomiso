# M0 compatibility matrix

Fill in during milestone M0. A row is only marked Yes or No with evidence: a log line in `m0-results/`, a screenshot, or a doc URL checked on the test date.

Test date: ____  ·  Claude plans: ____  ·  ChatGPT plans: ____

## Provider capabilities

| # | Capability | Docs said (8 Dec 2026) | Result | Evidence |
|---|---|---|---|---|
| 1 | Claude web/desktop: custom connector, read and write tools | Supported | | |
| 2 | Claude: OAuth handshake completes against our server | OAuth, request headers or none | | |
| 3 | Claude: asks for confirmation before a write tool | Unknown | | |
| 4 | Claude mobile: connector usable | Same infrastructure per docs | | |
| 5 | ChatGPT web: custom connector in developer mode | Supported | | |
| 6 | ChatGPT web: write tool works on our plans | Sources conflict | | |
| 7 | ChatGPT: OAuth handshake completes against our server | OAuth, none or mixed | | |
| 8 | ChatGPT: asks for confirmation before a write tool | Yes per docs | | |
| 9 | ChatGPT mobile: connector usable | Developer mode is web only per docs | | |
| 10 | Assistant can sync findings from earlier chats today (Claude) | Unknown | | |
| 11 | Assistant can sync findings from earlier chats today (ChatGPT) | Unknown | | |
| 12 | Claude Code Stop hook: stdin fields, transcript readable | Supported | Yes: fields as documented plus `last_assistant_message`. Transcript readable, and it already held the final reply | `m0-results/hooks.md` (4 Stop events, 2.1.332, 9 Dec 2026) |
| 13 | Claude Code SessionEnd hook: transcript readable | Bug reports say it can be missing | Yes for a `-p` session (`reason: other`). Interactive `/exit` untested | `m0-results/hooks.md` (1 SessionEnd event, 9 Dec 2026) |
| 14 | Codex hooks: config format, stdin fields, transcript readable | Supported, fields unconfirmed | Untested. The repo hooks were skipped because the project was untrusted. The format is per the docs | `m0-results/hooks.md`, `docs/M0-notes.md` §5. Needs runbook step 0.1 |
| 15 | Go MCP SDK: Streamable HTTP, tool annotations, auth helpers | Unverified | Yes (v1.9.1). Resource-server auth helpers only, no authorization server | `docs/M0-notes.md` §1, `go doc` on v1.9.1, 9 Dec 2026 |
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

Decision: ____
