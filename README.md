# Nōmiso

Nōmiso (脳みそ, "brains") is a shared research memory for a small team, three founders.

Everyone researches with AI: Claude, ChatGPT, Claude Code and Codex. Nōmiso keeps what each person found in one place, so the whole team can see:
- what everyone is working on;
- what the team has learned, topic by topic;
- where two people overlap or disagree.

In this team nothing is private. What you share, every teammate can search.

## How it works

| Where you work | How it reaches Nōmiso |
|---|---|
| Claude or ChatGPT chat | The Nōmiso connector. Once per chat the assistant asks "Share this chat with Nōmiso?" If you say yes, the findings are saved. |
| Claude Code or Codex | The `nomiso` CLI. A hook records the session, and every 15 minutes the session is summarised on your Mac and uploaded. Secrets are removed before anything leaves your Mac. |
| Anything else | Paste the chat into the web page, then pick what to share. |

The server, `nomisod`, then does the rest:
- **Files each finding into a research thread.** A thread is a topic.
- **Keeps a summary for every thread.** Every sentence in it points back to the findings it came from.
- **Looks across people every night.** It flags contradictions, duplicate work and findings that a newer one replaced.
- **Sends email:** a daily digest every evening, and a brief before each team meeting.

You can ask your assistant things like "what is the team's view on X?", "what is my teammate working on?" or "prepare me for today's meeting".

## Get started (each teammate)

Your admin sends you the server address. Below it is written as `https://<server>`.

1. **Sign in on the web.** Open `https://<server>/signin` and enter your email. You get an email with a link and a 6-digit code.
2. **Connect your assistants.** In Claude, go to Settings → Connectors → Add custom connector. In ChatGPT, go to Settings → Apps & Connectors → Create. Use the URL `https://<server>/mcp` and sign in with your email.
3. **Set up the CLI** (only if you use Claude Code or Codex). It needs Go 1.26 or newer:
   ```sh
   go install github.com/tushardhara/nomiso/cmd/nomiso@latest
   nomiso login --server https://<server>
   cd <your project>
   nomiso hook install --repo .     # only repos you opt in are captured
   nomiso schedule install          # uploads every 15 minutes
   nomiso doctor                    # checks that everything is set up
   ```
   Then approve the new hooks in Claude Code (`/hooks`) and in Codex (`/hooks`).

**Pausing.** Run `nomiso pause --for 2h` to stop capture for two hours, and `nomiso resume` to start again.

**Taking something back.** On your web page, withdraw an entry. It disappears from search, from thread summaries and from the next digest.

## Run the server (admin)

`nomisod` is one Go program with one SQLite file. It is backed up continuously to Cloudflare R2.

It needs:
- a host with Docker;
- Resend for email;
- a Claude API key for the background jobs;
- an R2 bucket.

The full runbooks:
- [docs/DEPLOY.md](docs/DEPLOY.md): install behind Caddy and Cloudflare, step by step.
- [docs/BACKUP.md](docs/BACKUP.md): backups, health checks and how to restore.

Add a teammate (there is no sign-up page):
```sh
docker compose exec nomisod nomisod admin person add <name> <email>
```

## Develop

Requires Go 1.26 or newer (`brew install go`).

```sh
make check        # vet, test, build: must pass before every commit
make run          # start nomisod on :8080
```

Read [AGENTS.md](AGENTS.md) before changing code, and [docs/PRD.md](docs/PRD.md) for what the product must do.

```
cmd/nomisod/        the server
cmd/nomiso/         the CLI
internal/           everything else: store, sign-in, OAuth, MCP tools, jobs, web pages
deploy/nomisod/     Docker image, Compose file and Caddy block for the server
deploy/litestream/  backup config
docs/               product spec, runbooks, test results
m0/, m0-results/    the first feasibility milestone (old, not used by the server)
```

## Status

- **Built:** milestones M1 to M3, in use by the team since 10 Dec 2026.
- **Tested:**
  - the unit tests;
  - an offline end-to-end check on a practice dataset;
  - a search benchmark.
- **Not done yet:**
  - **The live check of the AI jobs with real models** ([docs/M3-eval.md](docs/M3-eval.md)).
  - **A decision on embeddings:** search scored 76% on the benchmark, below the 80% target ([docs/M2-benchmark.md](docs/M2-benchmark.md)).
  - **The founders' first week of real use.**

## Documents

| File | What it is |
|---|---|
| [docs/PRD.md](docs/PRD.md) | What the product must do. The source of truth |
| [docs/DEPLOY.md](docs/DEPLOY.md) | Installing the server |
| [docs/BACKUP.md](docs/BACKUP.md) | Backups and restore |
| [docs/M3-eval.md](docs/M3-eval.md) | End-to-end checks, and how to run the live one |
| [docs/M2-benchmark.md](docs/M2-benchmark.md) | Search benchmark and the embeddings question |
| [docs/M1-notes.md](docs/M1-notes.md) | Notes on the outside services we rely on, with sources |
| [docs/prompts/M1-M3.md](docs/prompts/M1-M3.md) | The build plan and its status |
| [docs/M0-report.md](docs/M0-report.md) | Results of the first feasibility milestone |
