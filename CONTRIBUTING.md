# Contributing to Nōmiso

Thank you for helping. Nōmiso is a small self-hosted service: one Go server (`nomisod`), one SQLite file, one CLI (`nomiso`) and an MCP endpoint for Claude and ChatGPT. Read [`docs/PRD.md`](docs/PRD.md) before changing behaviour. It is the source of truth for what the product must do. [`AGENTS.md`](AGENTS.md) holds the same rules for AI coding agents.

## Set up

You need Go 1.26 or newer. `go.mod` sets `go 1.26.0`. The SQLite driver is pure Go (`modernc.org/sqlite`), so you don't need cgo or a C compiler.

```sh
git clone https://github.com/tushardhara/nomiso.git
cd nomiso
make check   # go vet, go test, then build bin/nomisod and bin/nomiso
make run     # build, then start nomisod on :8080
```

`make check` must pass before every commit. CI runs the same vet, test and build steps on every pull request.

Without any configuration, `nomisod` sends no email and calls no model. Two variables help in development:
- `NOMISO_DEV_MAILDIR=<dir>` writes sign-in emails to files in that directory.
- `NOMISO_DEV_LLM_REPLAY=<dir>` replays recorded model outputs.

See [`docs/configuration.md`](docs/configuration.md). Neither variable is ever set on a server.

## Project layout

```
cmd/nomisod/       the server binary
cmd/nomiso/        the CLI binary
internal/          all server and CLI logic, one package per concern (below)
deploy/            Docker image, Compose file, Caddy block and Litestream config
site/              the static landing page (see site/README.md)
docs/              the PRD, runbooks and milestone notes
scripts/           helper scripts (backup round trip, site build and test)
m0/, m0-results/   the first feasibility milestone; throwaway, never imported
```

The packages in `internal/`:

| Package | What it does |
|---|---|
| `admin` | `nomisod admin`, the only way to manage people and read LLM usage and cost |
| `api` | Small REST API under `/api/` for the CLI (`/api/me`, `/api/captures`) |
| `bench` | Retrieval benchmark over the seeded dataset |
| `cli` | The `nomiso` command line: sign-in, hook capture and its setup |
| `entrycheck` | Rules every new entry must pass, whichever route it came by |
| `eval` | End-to-end exit checks on the seeded dataset |
| `extract` | Turns a pasted chat into proposed entries |
| `jobs` | Durable job queue, scheduler and retention |
| `llm` | How background jobs call a language model |
| `mail` | Sends sign-in and invitation emails (SMTP, Resend, a development folder) |
| `mcpserver` | The MCP endpoint, `/mcp`, and its tools |
| `oauth` | OAuth 2.1 authorization server for the connectors and the CLI |
| `redact` | Finds credentials in text |
| `seed` | Loads a made-up dataset into a scratch database |
| `server` | Builds the HTTP handler for `nomisod` |
| `signin` | Sign-in by email (a link and a 6-digit code) |
| `store` | All SQL: the SQLite connection, numbered migrations and queries |
| `version` | Build version, set at link time |
| `web` | Signed-in web pages and the paste box |

## Making a change

- **Keep pull requests small.** One concern per PR. Work on a branch and open a PR against `main`; nobody pushes to `main` directly. The PR template asks for the tests you ran, migration impact and rollback.
- **Stay in scope.** Build what the current milestone in PRD section 17 lists. Deferred items are in PRD section 16. If you want something outside that, open a feature request first.
- **Verify before you build.** Check current official documentation for any library or service behaviour you rely on, and record the source URL in a comment or the PR.
- **Dependencies.** Use the standard library first. Add a module only when it does substantial work, and explain why in the commit message.

### Tests

New behaviour comes with tests. Bug fixes come with a test that fails without the fix.
- Tests run offline. They never call a real model or send real email.
- Some packages compare output with golden files in `testdata/`. Where a package has an `-update` flag, use it to rewrite them, for example `go test ./internal/jobs -update`. Review the diff before committing.
- Job tests replay recorded model outputs through `llm.Fake` (see below).

### Style

- `gofmt` every Go file.
- Wrap errors with context and return them. Don't log an error and carry on.
- Keep handlers thin. Logic lives in `internal/` packages, with tests.
- All SQL lives in `internal/store`. A schema change is a new numbered file in `internal/store/migrations/`. Don't edit a migration that has been merged: databases that already ran it will not run it again.
- Never put a token, API key, passphrase, model input or model output into an error message or a log line.

## Adding an LLM provider

`internal/llm` defines one interface:

```go
type LLM interface {
	Complete(ctx context.Context, req Request) (json.RawMessage, Usage, error)
}
```

A `Request` carries a job kind, the system instructions, the input as one JSON value and the JSON schema the output must match. `Complete` returns JSON that matches the schema, or an error.

What exists today:
- `Claude`, which calls the Claude API (`claude.go`).
- `Fake`, which replays recordings from `testdata` (`fake.go`).
- `Disabled`, which refuses every call.
- `Capped`, which wraps any of them with token caps (`caps.go`).

`chooseLLM` in `cmd/nomisod/main.go` picks one from environment variables. There is no provider switch yet.

To add a provider, follow what `Claude` does:
1. Implement `llm.LLM` inside `internal/llm`. The request checks, the schema check (`Schema.check`), usage recording (`record`) and the data-block prompt helpers are unexported, so a new provider belongs in that package.
2. Record one `llm_usage` row for every billed response, even when the output is then rejected.
3. Return `*OutputError` for an answer that is cut off, refused, not JSON or not matching the schema. Keep the API key, the input and the output out of `Error()`.
4. Read the key and model names from environment variables, as `config.go` does. Model names are configuration, not code.
5. Wire it into `chooseLLM`. Add tests against an `httptest` server, as `claude_test.go` does.

## Secrets

Never commit tokens, passphrases, API keys or `.env` files. `.gitignore` excludes the usual ones, but check `git status` before you commit. Read secrets from environment variables. If you commit a secret by mistake, revoke it first, then tell the maintainer. Removing it from git does not make it safe again.

Report security problems privately. See [`SECURITY.md`](SECURITY.md).

## License

Nōmiso is licensed under the [Apache License, Version 2.0](LICENSE). Unless you say otherwise in writing, any contribution you intentionally submit for inclusion is licensed under the same license, with no further terms or conditions (section 5 of the license). This is "inbound = outbound": there is no separate contributor agreement.

We don't require a CLA or a DCO sign-off. Only submit work that you have the right to license this way.
