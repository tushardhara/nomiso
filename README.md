<img src="site/assets/mark.svg" width="64" height="64" alt="Nōmiso mark: two brain hemispheres">

# Nōmiso

Shared research memory for small teams, inside the AI tools they already use.

Nōmiso (脳みそ, Japanese for "brains") is an open-source, self-hosted server. Each teammate shares findings, experiment results, decisions and open questions from Claude, ChatGPT, Claude Code or Codex. Anyone on the team can then ask their own assistant what the team knows, what a teammate is working on, or where two people disagree. Answers cite the entries they come from.

It is pull-based. Nōmiso sends no scheduled digest or meeting email; you ask when you need it. Email is used only for sign-in codes and invitations.

It is not a meeting recorder, chat app, project manager or document store, and it does not capture anything without consent.

Landing page: <https://tushardhara.github.io/nomiso/> (source in [`site/`](site/)).

## How it works

| Where you work | How it reaches Nōmiso |
|---|---|
| Claude or ChatGPT | The Nōmiso MCP connector. In a work chat the assistant asks once, "Share this chat with Nōmiso?" If you say yes, it saves what you found. Typing "nomiso sync" saves the chat once |
| Claude Code or Codex | The `nomiso` CLI, in repositories you opt in. It summarises sessions on your computer, removes secrets and uploads the entries |
| Anything else | Paste the chat on the web page and pick what to share |

The server, `nomisod`, keeps every shared entry searchable at once. With a language model configured, it also files entries into topic threads, keeps a cited summary for each thread and looks for contradictions and duplicate work every night. Without one, capture, search, team context and meeting briefs still work.

Ask your assistant, for example:
- "What does the team know about our pricing tests?"
- "What is Sam working on this week?"
- "Prepare me for today's meeting."

You can correct or withdraw your own entries at any time. A withdrawn entry leaves search, summaries and links at once.

## Quickstart

On a machine with Docker:

```sh
git clone https://github.com/tushardhara/nomiso.git && cd nomiso
docker compose up -d
docker compose exec nomisod nomisod admin bootstrap alex alex@example.com
```

Then open <http://localhost:8080/signin>. Out of the box nothing leaves the machine: sign-in emails are written to a folder in the volume, and no model is called. The full walk-through, including the public `https` address that Claude and ChatGPT need, is [docs/quickstart.md](docs/quickstart.md).

Each teammate then connects their assistant: [docs/connectors.md](docs/connectors.md).

## Models and providers

No model is needed to capture, search or prepare a meeting. For the background jobs (filing, thread summaries, review, paste extraction) you choose one provider (Anthropic, OpenAI or an endpoint that serves its Responses API, Gemini, or a local Ollama), a model for each job, and daily token caps. Hybrid search with embeddings is optional and off by default. What each provider is sent: [docs/models.md](docs/models.md) and [docs/architecture.md](docs/architecture.md#privacy-boundary).

## Self-host or the free cloud

Self-hosting is the product. Every installation gets every feature, with no paid tier. One installation serves one trusted team: everything shared is visible to everyone on it.

A free hosted cloud, for small teams to try Nōmiso without running a server, is being evaluated. What exists is a supervised kit, [`deploy/cloud`](deploy/cloud/) ([docs/cloud.md](docs/cloud.md)): an operator creates each team's workspace by hand on one shared machine, with its own container and database and at most 5 people. It is for internal validation only. It is not a launched service, there is no public sign-up, and the owner must approve a budget before any public launch. Nothing about it is promised.

## Documentation

All documents, one line each: [docs/index.md](docs/index.md). The most used:

- [quickstart.md](docs/quickstart.md): run it with Docker Compose.
- [DEPLOY.md](docs/DEPLOY.md): self-host behind Caddy on a VPS.
- [configuration.md](docs/configuration.md): every setting.
- [connectors.md](docs/connectors.md): connect Claude, ChatGPT and the CLI.
- [admin.md](docs/admin.md): the first admin, invitations, disabling people.
- [backup-restore.md](docs/backup-restore.md): backups and restore.

## Status

No release is tagged yet. What is tested and what is not:

- `make check` runs the unit and integration tests, including an offline end-to-end check on a fictional dataset and a search benchmark ([docs/M3-eval.md](docs/M3-eval.md), [docs/retrieval-benchmark.md](docs/retrieval-benchmark.md)).
- The model adapters are tested against recorded API shapes. Answer quality with real models has not been measured.
- macOS and Linux are supported for the CLI; Windows is not ([docs/cli.md](docs/cli.md)).
- Custom connectors depend on your Claude or ChatGPT plan ([docs/connectors.md](docs/connectors.md)).

Nōmiso was first built for, and is used by, a three-founder team. Their setup is kept as an opt-in profile: [examples/playable](examples/playable/).

## Develop

Requires Go 1.26 or newer.

```sh
make check        # vet, test, build: must pass before every commit
make run          # start nomisod on :8080
```

Read [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md) before changing code.

```
cmd/nomisod/         the server
cmd/nomiso/          the CLI
internal/            store, sign-in, OAuth, MCP tools, jobs, web pages, providers
Dockerfile, compose.yaml, env.example
                     the standalone install (docs/quickstart.md)
deploy/nomisod/      image, Compose file and Caddy block for an install behind Caddy
deploy/litestream/   continuous backup config
deploy/cloud/        supervised workspaces for several teams on one host (docs/cloud.md)
examples/playable/   the founding team's profile
site/                the landing page: static HTML, CSS and JS
docs/                guides, the product requirements, benchmarks
m0/, m0-results/     the first feasibility experiment (not used by the server)
```

## License and security

Apache License 2.0: [LICENSE](LICENSE) and [NOTICE](NOTICE). Report vulnerabilities privately, as described in [SECURITY.md](SECURITY.md).
