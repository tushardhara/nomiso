# Documentation

## Run it

| Document | What it covers |
|---|---|
| [quickstart.md](quickstart.md) | Run Nōmiso on one machine with Docker Compose; upgrade; versions and platforms |
| [DEPLOY.md](DEPLOY.md) | Self-host behind Caddy on a VPS, with Cloudflare in front and Litestream to R2 (the `deploy/nomisod` kit) |
| [configuration.md](configuration.md) | Every environment variable nomisod and the CLI read: default, purpose, when required, secret or not |
| [admin.md](admin.md) | The first admin, invitations, disabling people and what the admin role may do |
| [mail.md](mail.md) | Sign-in and invitation email: SMTP, Resend, development mode or disabled |
| [models.md](models.md) | LLM providers, what each job sends, output checks, token caps and prices |
| [retrieval-benchmark.md](retrieval-benchmark.md) | Optional hybrid search with embeddings, and the benchmark behind keeping it off by default |
| [backup-restore.md](backup-restore.md) | The default backup: `nomisod admin backup` and `restore`, and the restore-failed marker |
| [BACKUP.md](BACKUP.md) | Optional continuous backup with Litestream to R2, health checks and the restore drill |
| [export-format.md](export-format.md) | Team and personal export, and import into another installation |
| [cloud.md](cloud.md) | The supervised cloud kit: several teams' workspaces on one host, for internal validation only; no public sign-up |

## Use it

| Document | What it covers |
|---|---|
| [connectors.md](connectors.md) | Sign in, connect Claude, ChatGPT, Claude Code and Codex, the OAuth flow and what each MCP tool does |
| [cli.md](cli.md) | The `nomiso` CLI on macOS and Linux: credentials, the schedule, unsupported environments, uninstall |

## How it works

| Document | What it covers |
|---|---|
| [architecture.md](architecture.md) | The parts of nomisod, the store, the jobs and what leaves the server |
| [PRD-oss.md](PRD-oss.md) | The open-source product direction (15 Dec 2026), which supersedes the PRD where they conflict |
| [PRD.md](PRD.md) | The original product requirements, v0.3 (9 Dec 2026) |
| [oss/plan.md](oss/plan.md) | The open-source build plan, split into pull requests |
| [oss/baseline.md](oss/baseline.md) | The baseline and audit the open-source work started from |
| [oss/rights-review.md](oss/rights-review.md) | The rights review for the Apache-2.0 release: contributors, dependencies, assets |

## Results and records

| Document | What it covers |
|---|---|
| [M1-notes.md](M1-notes.md) | Checks of the outside services Nōmiso relies on, with sources (9 and 10 Dec 2026) |
| [M2-benchmark.md](M2-benchmark.md) | The M2 search benchmark and placement check, FTS5 only |
| [M3-eval.md](M3-eval.md) | The end-to-end checks on the fictional dataset, and how to run the live one |
| [HOSTING.md](HOSTING.md) | How the M0 stub was hosted on a shared server (historical; documents `deploy/vps/`) |
| [prompts/](prompts/) | The prompts the milestones were built from |
| [archive/](archive/) | The M0 feasibility experiment: matrix, notes, report, runbook and its prompts |

Elsewhere in the repository: [README](../README.md), [CONTRIBUTING](../CONTRIBUTING.md), [SECURITY](../SECURITY.md), [CHANGELOG](../CHANGELOG.md) and [examples/playable](../examples/playable/), the founding team's profile.
