# Open-source build plan

The implementation plan for [`docs/PRD-oss.md`](../PRD-oss.md), split into small pull requests. Every PR targets `main`; one that builds on another says "merge after #N" and contains its commits until that one merges. Each PR lists its files, tests, migration impact, rollback and manual steps in its description, and states which checks were run and which were not.

Baseline and audit: [`baseline.md`](baseline.md).

## Rules for every PR

- `make check` passes before every commit; new behaviour comes with tests.
- The Playable installation keeps working: its texts are frozen in golden files, and an upgrade fixture proves the unchanged environment still yields the Playable profile, India time, Resend and the Claude API.
- No secrets, host names or private data in files, commits or PR text. No history rewriting. No live server step, live model spend or hosted resource without the owner.
- External APIs (OpenAI, Gemini, Ollama, GitHub Actions, Compose) are coded from their current official documentation, with the URL recorded. Live checks are reported as not run until they are run.

## Migration numbers

| Number | PR |
|---|---|
| 0012 | M1 config: `install_settings`, Playable upgrade marker |
| 0013 | M3 invitations |
| 0014 | M5 embeddings |

## Pull requests

Merge them in this order. Each later PR already has the earlier ones it conflicts with merged in, so every merge in this order is clean; merging all of them in order was checked on 15 Dec 2026: `make check`, the compose smoke test and the cloud isolation test pass.

| # | PR | Milestone | Branch | What | Merge after |
|---|---|---|---|---|---|
| 1 | #38 | M0 | `oss/m0-baseline` | This plan, the baseline and audit, the PRD in the repo, AGENTS.md updated | — |
| 2 | #39 | M1 | `oss/m1-config` | `internal/config` (typed, validated, versioned), `internal/org` profiles, `NOMISO_TIMEZONE`, Playable upgrade marker (migration 0012), golden files, DST tests | — |
| 3 | #45 | M1 | `oss/m1-site` | Original artwork in place of the fan art; no franchise references | — |
| 4 | #40 | M1 | `oss/m1-license` | Apache-2.0 LICENSE and NOTICE, rights review, CONTRIBUTING, SECURITY, issue/PR templates, CHANGELOG | #45 |
| 5 | #41 | M3 | `oss/m3-cli-linux` | CLI on Linux: protected credential file, systemd user timer, `xdg-open`, doctor | — |
| 6 | #42 | M2 | `oss/m2-pull` | No scheduled digest, meeting or correction emails; queued ones retired at start-up; on-demand `prepare_meeting` | #39 |
| 7 | #43 | M3 | `oss/m3-mail` | `NOMISO_MAIL_PROVIDER=smtp|resend|dev|disabled`, SMTP with TLS and auth | #42 |
| 8 | #44 | M3 | `oss/m3-admin` | Admin role, bootstrap, invitations (single-use, expiring), `/admin` (migration 0013) | #42 |
| 9 | #46 | M3 | `oss/m3-portability` | Verified backup and restore; versioned JSON export and import; personal export | #44 |
| 10 | #47 | M4 | `oss/m4-providers` | `NOMISO_LLM_PROVIDER`, OpenAI adapter, capability status | #43 |
| 11 | #48 | M4 | `oss/m4-ollama-gemini` | Ollama and Gemini adapters, opt-in live Ollama check | #47 |
| 12 | #49 | M1 | `oss/m1-compose` | Root `Dockerfile`, `compose.yaml`, CI compose smoke test, release workflow | #39 |
| 13 | #50 | M5 | `oss/m5-hybrid` | Opt-in hybrid retrieval (migration 0014), public held-out benchmark | #49 (and #44) |
| 14 | #51 | M2 | `oss/m2-retire-digest` | LLM digest and brief code deleted, digest job kind retired, eval scores `prepare_meeting` | #50 |
| 15 | #52 | M6 | `oss/m6-cloud` | Supervised cloud kit: one isolated nomisod per workspace, `NOMISO_MAX_PEOPLE`, isolation tests | #51 |
| 16 | #53 | M7 | `oss/docs` | README, configuration, architecture, connectors, deployment; `examples/playable`; M0-era documents archived | #52 |

**Use "Create a merge commit"** for every one of these PRs. Each later branch carries the earlier PRs' commits with their conflicts already settled; a squash or rebase merge gives those commits new identities, and the settled conflicts come back.

Migrations must reach a database in number order: the runner skips any version at or below the highest one applied, so 0013 (#44) must be applied before 0014 (#50).

## Needs the owner

- Merging the license PR confirms the rights review.
- Replacement or confirmation of the remaining AI-generated site stills.
- Live model runs (Anthropic, OpenAI, Gemini) need keys on the machine that runs them; Ollama runs locally.
- Any step on the live server, including the upgrade to these PRs.
- Free-cloud launch: host, region, limits, the data and provider policy (`docs/cloud.md` placeholders), budget approval, and opening registration. #52 is a supervised kit only.
- GitHub settings: private vulnerability reporting (SECURITY.md points to it) and the first `v*` tag, which is the release workflow's first real run.
- The upgrade of the live installation: back it up first; migrations 0012 to 0014 run on start, in order.
