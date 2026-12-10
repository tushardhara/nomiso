# Nōmiso

Nōmiso (脳みそ, "brains") is the shared research memory of the three Playable founders. It records what each person is investigating with AI, what the team has learned, where work overlaps or disagrees, and why decisions were made. It works inside Claude, ChatGPT, Claude Code and Codex, and sends a daily digest and a brief before each meeting.

**Status:** M0 (capture feasibility) closed on 9 Dec 2026, with the founder tests deferred. Building M1 to M3 (`docs/prompts/M1-M3.md`). Nothing here is usable yet.

## Documents

| File | What it is |
|---|---|
| [docs/PRD.md](docs/PRD.md) | Product requirements, v0.3. The source of truth |
| [docs/M0-matrix.md](docs/M0-matrix.md) | Provider compatibility matrix, filled in during M0 |
| [docs/M0-notes.md](docs/M0-notes.md) | M0 doc checks with sources, and PRD corrections |
| [docs/M0-runbook.md](docs/M0-runbook.md) | Every manual M0 test, in one pass |
| [docs/M0-report.md](docs/M0-report.md) | M0 results and the go/no-go for M1 |
| [docs/HOSTING.md](docs/HOSTING.md) | Hosting the M0 stub on a shared host behind its existing Caddy |
| [docs/M1-notes.md](docs/M1-notes.md) | M1 doc checks with sources: CIMD, Claude and ChatGPT clients, Resend, Litestream with R2, Claude API |
| [docs/BACKUP.md](docs/BACKUP.md) | Backup with Litestream to Cloudflare R2: setup, health checks and the timed restore drill |
| [docs/DEPLOY.md](docs/DEPLOY.md) | Deploying `nomisod` on the shared host behind Cloudflare and its Caddy: the runbook, networking and the client-IP choice (prepared, not run) |
| [docs/M2-benchmark.md](docs/M2-benchmark.md) | The M2 retrieval benchmark and placement check on the seeded dataset: results, and the decision on embeddings (awaiting the user) |
| [docs/M3-eval.md](docs/M3-eval.md) | The M2 and M3 exit checks on the seeded dataset, end to end: what the offline eval shows, the steps for the live run (`nomisod admin eval`, prepared, not run), the pass criteria, and what code alone cannot close |
| [docs/prompts/M0.md](docs/prompts/M0.md) | The prompt that runs milestone M0 with a coding agent |
| [docs/prompts/M1-M3.md](docs/prompts/M1-M3.md) | The build plan for M1 to M3, with its status table |
| [docs/prompts/M0-pilot.md](docs/prompts/M0-pilot.md) | The prompt that walks Tushar through the solo pilot (runbook step 0) |
| [docs/prompts/M0-no-typing.md](docs/prompts/M0-no-typing.md) | The prompt for the follow-up test: can capture work with no typing at all |
| [AGENTS.md](AGENTS.md) | Rules for coding agents working in this repo |

## Layout

```
cmd/nomisod/     server binary (only /healthz so far)
cmd/nomiso/      CLI binary: sign-in, hook capture, flush, hook install, schedule, doctor
internal/        shared packages
docs/            PRD, M0 matrix, prompts
scripts/         helper scripts (hook probe for M0, backup round trip)
m0/              throwaway M0 code: stub server, FTS5 proof, results summarizer
m0-results/      M0 evidence (raw/ is gitignored)
deploy/vps/      M0 stub on a shared host: Dockerfile, Compose, Caddy fragment
deploy/litestream/  Litestream config for nomisod's backup to R2 (docs/BACKUP.md)
deploy/nomisod/  nomisod on the shared host: image, Compose, Caddy block, env examples (docs/DEPLOY.md)
```

## Develop

Requires Go 1.26 or newer (`brew install go`).

```sh
make check        # vet, test, build
make run          # start nomisod on :8080
curl localhost:8080/healthz
```

## Start milestone M0

```sh
brew install go gh cloudflared
git clone https://github.com/tushardhara/nomiso.git && cd nomiso
claude            # or: codex
```

Then tell the agent: `Read docs/prompts/M0.md and follow it.`
