# Contributing to Nōmiso

Thank you for helping. Nōmiso is one Go server (`nomisod`), one SQLite file, one CLI (`nomiso`) and an MCP endpoint for Claude and ChatGPT. You do not need to read the design records to fix a bug.

## Set up

You need Go 1.26 or newer. The SQLite driver is pure Go (`modernc.org/sqlite`), so you do not need cgo or a C compiler.

```sh
git clone https://github.com/tushardhara/nomiso.git
cd nomiso
make check   # go vet, go test, then build bin/nomisod and bin/nomiso
make run     # build, then start nomisod on :8080
```

`make check` must pass before every commit. CI runs the same vet, test and build steps on every pull request. It also runs a Docker Compose smoke test (`scripts/compose-smoke.sh`).

With no configuration, `nomisod` sends no email and calls no model. Two variables help in development:

- `NOMISO_DEV_MAILDIR=<dir>` writes sign-in emails to files in that folder.
- `NOMISO_DEV_LLM_REPLAY=<dir>` replays recorded model outputs.

Never set either on a server. All settings: [docs/configuration.md](docs/configuration.md).

## Project layout

```
cmd/nomisod/       the server
cmd/nomiso/        the CLI
internal/          all server and CLI logic, one package per concern
deploy/            the deploy/nomisod kit, Litestream config, the cloud kit
site/              the static landing page (site/README.md)
docs/              user guides, reference, benchmarks, design records
examples/playable/ the founding team's organization profile
scripts/           backup round trip, Compose smoke test, release and site scripts
```

[docs/architecture.md](docs/architecture.md) explains how the packages fit together.

## Make a change

1. Open an issue first for anything larger than a bug fix.
2. Work on a branch. Keep one concern per pull request.
3. Add tests. A bug fix comes with a test that fails without the fix.
4. Run `make check`.
5. Open a pull request against `main`. The template asks for the tests you ran, migration impact and rollback.

Nobody pushes to `main` directly.

### Tests

- Tests run offline. They never call a real model or send real email.
- Some packages compare output with golden files in `testdata/`. Where a package has an `-update` flag, use it to rewrite them, for example `go test ./internal/jobs -update`. Review the diff before you commit.
- Job tests replay recorded model outputs through `llm.Fake`.
- The `playable_*` golden files pin the founding team's texts. A change there must be on purpose.

### Style

- `gofmt` every Go file.
- Wrap errors with context and return them. Do not log an error and carry on.
- Keep handlers thin. Logic lives in `internal/` packages, with tests.
- All SQL lives in `internal/store`. A schema change is a new numbered file in `internal/store/migrations/`. Never edit a merged migration: databases that already ran it will not run it again.
- Never put a token, API key, passphrase, model input or model output in an error message or a log line.
- Standard library first. Add a dependency only when it does substantial work, and say why in the commit message.
- Check current official docs for any library or service behaviour you rely on, and put the source URL in a comment or the pull request.

## Add an AI provider

`internal/llm` defines one interface:

```go
type LLM interface {
	Complete(ctx context.Context, req Request) (json.RawMessage, Usage, error)
}
```

`Complete` returns JSON that matches the request's schema, or an error. Providers today are in `claude.go`, `openai.go`, `gemini.go` and `ollama.go`. To add one, copy what `openai.go` does:

1. Implement `llm.LLM` inside `internal/llm`. The request checks, schema check, usage recording and prompt helpers are unexported, so a new provider belongs in that package.
2. Record one `llm_usage` row for every billed response, even when the output is then rejected.
3. Return `*OutputError` for an answer that is cut off, refused, not JSON or not matching the schema. Keep the API key, the input and the output out of `Error()`.
4. Read the key and model names from environment variables. Model names are configuration, not code.
5. Add it to `Providers` and to the switches in `config.go` (`SetupFromEnv`, `Setup.New` and `Setup.Describe`), and document its variables in `docs/configuration.md` (a test checks every variable has a row).
6. Add tests against an `httptest` server, as `openai_test.go` does.

## Secrets

Never commit tokens, passphrases, API keys or `.env` files. `.gitignore` excludes the usual ones, but check `git status` before you commit.

If you commit a secret by mistake, revoke it first, then tell the maintainer. Removing it from git does not make it safe again.

Report security problems privately, as [SECURITY.md](SECURITY.md) describes.

## Licence

Nōmiso is licensed under the [Apache License, Version 2.0](LICENSE). Any contribution you submit for inclusion is licensed under the same licence, unless you say otherwise in writing (section 5 of the licence). There is no separate contributor agreement, CLA or DCO sign-off. Only submit work you have the right to license this way.
