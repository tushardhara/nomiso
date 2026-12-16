# Agent guide for Nōmiso

Nōmiso is a self-hosted shared memory for small teams using different AI assistants. It is one Go server (`nomisod`) with one SQLite file, a CLI (`nomiso`), an MCP endpoint for Claude and ChatGPT, and optional background jobs that use an AI model. One installation serves one trusted team.

This file has two parts. Follow the one that matches your task.

## Installing Nōmiso for a user

Follow [docs/quickstart.md](docs/quickstart.md) step by step. For a server the whole team uses, follow [docs/self-host.md](docs/self-host.md).

You may do these without asking:

- Check prerequisites: `git --version`, `docker compose version` (2.24 or newer; v5 is fine) and whether port 8080 is free (`lsof -iTCP:8080 -sTCP:LISTEN` prints nothing, and `curl http://localhost:8080/healthz` is refused).
- Clone the repository into the current folder, unless the user names another one. Start the server and run the health check. Give the first `docker compose up` a timeout of at least 10 minutes, because it builds the image.
- Read `docker compose logs nomisod` and use the troubleshooting table in the quickstart.

Check before you act. Stop and ask the user if any of these is true:

- A `nomiso` folder already exists where you would clone.
- `docker volume ls` shows `nomiso_data`. Compose names the volume after the clone folder, so another checkout in a folder called `nomiso` would share it. Volumes named `buildx_...` are build caches, not data.
- Something already answers on port 8080.

Ask the user first:

- Whether they want fictional demo data. It must be loaded before the first admin is added.
- The short name and email for the first admin. The short name uses a-z, 0-9 and `-`. If the user gives a full name, suggest a short one and confirm it.
- Before making the server reachable from the internet: DNS, Caddy or another proxy, firewall rules or tunnels.
- Before spending money, buying cloud resources or adding a paid AI provider key.
- Before installing system software or changing system-wide settings.
- Before running `docker compose down -v`, the rollback in [docs/upgrade.md](docs/upgrade.md), or anything else that deletes data.

These steps belong to the user. Give them exact instructions and wait:

- Signing in. Give them the mailbox command from the quickstart to run themselves. Do not run it yourself: it prints a live sign-in code and link. Never type codes or open sign-in links for them.
- Adding a connector in Claude or ChatGPT, and pressing **Allow**.
- Inviting other people.
- Opting a repository in to capture (`nomiso hook install`).

Never:

- Commit `.env`, keys or tokens, or print them.
- Turn off sign-in, set `NOMISO_DEV_LLM_REPLAY`, or bypass the sharing question. (`compose.yaml` sets `NOMISO_DEV_MAILDIR` for the local mailbox. That is expected; real mail settings replace it.)
- Upload or share anyone's research on their behalf.

Claude and ChatGPT cannot reach `localhost`. A local install works with the web pages and the `nomiso` CLI. Connecting Claude or ChatGPT needs a public https address.

When you finish, report: the health check result, the sign-in address, what the user still has to do, and anything that failed.

## Changing the code

Start with [CONTRIBUTING.md](CONTRIBUTING.md). It has the setup, project layout and pull request steps.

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

1. Check current official docs before relying on any library or service behaviour. Put the source URL in a comment or the PR.
2. Out of scope: billing, paid tiers, Slack or webhook notifications, a shared multi-tenant database, RBAC or SSO, and Windows support.
3. Use fictional data only in tests, demos, benchmarks and docs.
4. Never commit secrets. Never log a token. Read secrets from environment variables.
5. Standard library first. Add a dependency only when it does substantial work, and say why in the commit message.
6. New behaviour comes with tests.
7. Never edit a merged migration in `internal/store/migrations/`. Add a new numbered file.
8. Work on a branch, in small commits, and open a pull request. Do not push to `main`.
9. This repository is public. No host names, IP addresses, account ids, real email addresses, private paths or credentials in files, commits or PR text.
10. Report honestly. Say what is untested. Replayed or mocked model tests are not live model results.

[docs/PRD.md](docs/PRD.md) is the original design record. Code cites its section numbers, and tests compare its Appendix A and section 10.4 with the code word for word.

## Names

- Product: Nōmiso. Plain form: `nomiso`.
- Server binary: `nomisod`. CLI binary: `nomiso`.
- Sync phrase users type: "nomiso sync".
- MCP tools: `sync_research`, `search_brain`, `get_team_context`, `get_thread`, `prepare_meeting`, `correct_entry`, `delete_entry`.
