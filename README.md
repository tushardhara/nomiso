# Nōmiso

Nōmiso (脳みそ, "brains") is the shared research memory of the three Playable founders. It records what each person is investigating with AI, what the team has learned, where work overlaps or disagrees, and why decisions were made. It works inside Claude, ChatGPT, Claude Code and Codex, and sends a daily digest and a brief before each meeting.

**Status:** design complete, milestone M0 (capture feasibility) not started. Nothing here is usable yet.

## Documents

| File | What it is |
|---|---|
| [docs/PRD.md](docs/PRD.md) | Product requirements, v0.2. The source of truth |
| [docs/M0-matrix.md](docs/M0-matrix.md) | Provider compatibility matrix, to be filled in during M0 |
| [docs/prompts/M0.md](docs/prompts/M0.md) | The prompt that runs milestone M0 with a coding agent |
| [AGENTS.md](AGENTS.md) | Rules for coding agents working in this repo |

## Layout

```
cmd/nomisod/     server binary (only /healthz so far)
cmd/nomiso/      CLI binary (only "version" so far)
internal/        shared packages
docs/            PRD, M0 matrix, prompts
scripts/         helper scripts (hook probe for M0)
m0/              throwaway M0 stub, created during M0
```

## Develop

Requires Go 1.23 or newer (`brew install go`).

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
