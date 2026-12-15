# Agent guide for Nōmiso

## What this is

Nōmiso is an open-source, self-hostable shared memory for small teams and their AI assistants: one Go server (`nomisod`) with one SQLite file, one CLI (`nomiso`), an MCP endpoint for Claude and ChatGPT, and optional background LLM jobs. One trusted team per installation. Read `docs/PRD-oss.md` before changing anything: it is the product direction and supersedes `docs/PRD.md` where they conflict. `docs/PRD.md` (v0.3) still holds the consent, evidence, withdrawal and security invariants the code cites by section number; keep them.

The Playable founding team's installation is the first user. Its texts and behaviour are kept as the `playable` organization profile (golden files in `internal/mcpserver`, `internal/web`, `internal/extract`); never change them by accident.

## Current milestone

**Open-source build, M0 to M7** of `docs/PRD-oss.md` section 8, in the order and PRs of `docs/oss/plan.md`. M0 (baseline and audit) is `docs/oss/baseline.md`. The old M0 to M3 plan (`docs/prompts/M1-M3.md`) is complete; its documents are history, not setup.

## Rules

1. **Verify before you build.** PRD items marked DOC, CONFLICT or TEST are unverified. Check the current official docs for any library or product behaviour before relying on it, and record the source URL. Do not code from memory of an API.
2. **Scope.** Build only what `docs/PRD-oss.md` and `docs/oss/plan.md` list. No billing, paid tiers, Slack or webhook notifications, shared multi-tenant database, RBAC/SSO or Windows support.
3. **M0 code is throwaway.** It lives under `m0/` and is never imported by `cmd/` or `internal/`.
4. **Fictional data only** in tests, demos, benchmarks and docs. Demo data is never seeded into a real installation automatically.
5. **Secrets.** Never commit tokens, passphrases, API keys or `.env` files. Never log a token. Read secrets from environment variables.
6. **Dependencies.** Standard library first. Add a dependency only when it does substantial work, and say why in the commit message.
7. **Tests.** New behaviour comes with tests. `make check` must pass before every commit.
8. **Git.** Work on a branch, small commits, open a pull request. Do not push to `main`.
9. **Ask when blocked.** Steps that need a person (signing in, adding a connector, typing in a chat app) are the user's. Stop and give exact instructions.
10. **Report honestly.** If something is untested or failed, say so in the report. Do not mark a check as passing without evidence; replayed or mocked model tests are not live model results.
11. **Public repository.** No host names, IP addresses, account ids, real email addresses, private paths or credentials in files, commits or PR text. No history rewriting without the owner.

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
