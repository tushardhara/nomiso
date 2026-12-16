# Agent guide for Nōmiso

Nōmiso is a self-hosted shared memory for small teams using different AI assistants. It is one Go server (`nomisod`) with one SQLite file, a CLI (`nomiso`), an MCP endpoint for Claude and ChatGPT, and optional background jobs that use an AI model. One installation serves one trusted team.

This file has two parts. Follow the one that matches your task.

## Installing Nōmiso for a user

Follow [docs/quickstart.md](docs/quickstart.md). For a server the whole team uses, follow [docs/self-host.md](docs/self-host.md).

You may do these without asking:

- Check `git --version` and `docker compose version` (2.24 or newer). Check that port 8080 is free: `lsof -iTCP:8080 -sTCP:LISTEN` prints nothing.
- Clone into the current folder, unless the user names another. Start the server and check its health. Allow 10 minutes for the first `docker compose up`, because it builds the image.
- Read `docker compose logs nomisod` and use the quickstart's troubleshooting table.

Stop and ask the user if:

- a `nomiso` folder already exists there;
- `docker volume ls` shows `nomiso_data`. Compose names the volume after the folder, so it may hold another install's data. `buildx_...` volumes are build caches;
- something already answers on port 8080.

Ask the user first:

- whether they want fictional demo data. It must be loaded before the first admin is added;
- the first admin's short name (a-z, 0-9 and `-`) and email;
- before exposing the server to the internet, spending money, adding a paid AI provider key, installing system software or changing system settings;
- before `docker compose down -v`, a rollback ([docs/upgrade.md](docs/upgrade.md)) or anything else that deletes data.

Leave these to the user, with exact instructions:

- Signing in. Give them the quickstart's mailbox command. Do not run it yourself: it prints a live sign-in code and link.
- Adding a connector in Claude or ChatGPT, and pressing **Allow**.
- Inviting people, and opting a repository in to capture (`nomiso hook install`).

Never commit or print `.env`, keys or tokens. Never turn off sign-in, set `NOMISO_DEV_LLM_REPLAY`, bypass the sharing question or share anyone's research for them. `compose.yaml` sets `NOMISO_DEV_MAILDIR` for the local mailbox; that is expected.

Claude and ChatGPT cannot reach `localhost`. They need a public https address.

When you finish, report the health check, the sign-in address, what the user still has to do, and anything that failed.

## Changing the code

Start with [CONTRIBUTING.md](CONTRIBUTING.md).

```sh
make check   # go vet, go test, go build: must pass before every commit
make run     # run nomisod on :8080
```

Keep these behaviours. Tests guard most of them.

- Consent. Assistants ask before saving a chat. The CLI captures only opted-in repositories.
- The author of every entry is the signed-in person. Only the author can correct or withdraw it, admins included.
- A withdrawal reaches every derived store: search, embeddings, summaries, links and insights.
- Drafts and withdrawn entries never go to a model or an embedding provider.
- Pull-based: no scheduled email. Email is only for sign-in codes and invitations.
- AI models stay optional. Capture, search, team context and meeting briefs work without one.
- The `playable` organization profile keeps its texts. Golden files in `internal/mcpserver`, `internal/web` and `internal/extract` pin them.

Rules:

1. Check current official docs before relying on a library or service. Put the URL in a comment or the PR.
2. Out of scope: billing, paid tiers, Slack or webhook notifications, a shared multi-tenant database, RBAC or SSO, and Windows support.
3. Use fictional data only in tests, demos, benchmarks and docs.
4. Never commit secrets. Never log a token. Read secrets from environment variables.
5. Standard library first. Add a dependency only when it does substantial work, and say why in the commit message.
6. New behaviour comes with tests.
7. Never edit a merged migration in `internal/store/migrations/`. Add a new numbered file.
8. Work on a branch, in small commits, and open a pull request. Do not push to `main`.
9. This repository is public. No host names, IP addresses, account ids, real emails, private paths or credentials in files, commits or PRs.
10. Report honestly. Say what is untested. Replayed or mocked model tests are not live model results.

[docs/PRD.md](docs/PRD.md) is the original design record. Code cites its section numbers, and tests compare its Appendix A and section 10.4 with the code word for word.

## Names

- Product: Nōmiso. Plain form: `nomiso`.
- Server binary: `nomisod`. CLI binary: `nomiso`.
- Sync phrase users type: "nomiso sync".
- MCP tools: `sync_research`, `search_brain`, `get_team_context`, `get_thread`, `prepare_meeting`, `correct_entry`, `delete_entry`.
