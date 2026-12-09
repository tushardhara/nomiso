# Agent guide for Nōmiso

## What this is

A small self-hosted service: one Go server (`nomisod`) with one SQLite file, one CLI (`nomiso`), an MCP endpoint for Claude and ChatGPT, and background LLM jobs. Single team, three users. Read `docs/PRD.md` before changing anything. It is the source of truth.

## Current milestone

**M0 is closed** (9 Dec 2026). Its founder run is deferred, so the M0 gate is not evaluated yet. **Current work: M1, then M2 and M3**, in that order, per `docs/PRD.md` section 17 and the PR plan in `docs/prompts/M1-M3.md`. Do not start M4 or anything beyond M3 unless the user says so.

## Rules

1. **Verify before you build.** PRD items marked DOC, CONFLICT or TEST are unverified. Check the current official docs for any library or product behaviour before relying on it, and record the source URL. Do not code from memory of an API.
2. **Scope.** Build only what the current milestone lists. Deferred items are listed in PRD section 16.
3. **M0 code is throwaway.** It lives under `m0/` and is never imported by `cmd/` or `internal/`.
4. **No real research data in M0.** Dummy data only.
5. **Secrets.** Never commit tokens, passphrases, API keys or `.env` files. Never log a token. Read secrets from environment variables.
6. **Dependencies.** Standard library first. Add a dependency only when it does substantial work, and say why in the commit message.
7. **Tests.** New behaviour comes with tests. `make check` must pass before every commit.
8. **Git.** Work on a branch, small commits, open a pull request. Do not push to `main`.
9. **Ask when blocked.** Steps that need a person (signing in, adding a connector, typing in a chat app) are the user's. Stop and give exact instructions.
10. **Report honestly.** If something is untested or failed, say so in the report. Do not mark a matrix row as passing without evidence in `m0-results/`.

## Names

- Product: Nōmiso. Typed form: `nomiso`.
- Server binary: `nomisod`. CLI binary: `nomiso`.
- Sync phrase users type: "nomiso sync".
- MCP tool names stay descriptive: `sync_research`, `search_brain`, `get_team_context`, `get_thread`, `prepare_meeting`, `correct_entry`, `delete_entry`.

## Commands

```sh
make check   # go vet, go test, go build
make run     # run nomisod on :8080
```

## Style

- Go 1.26+, `gofmt`, standard project layout as in the README.
- Errors are wrapped with context and returned, not logged and swallowed.
- Handlers are thin. Logic lives in `internal/` packages with tests.
- SQL lives in `internal/store` with numbered migrations (from M1).
