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

| Milestone | Branch | What |
|---|---|---|
| M0 | `oss/m0-baseline` | This plan, the baseline and audit, the PRD in the repo, AGENTS.md updated |
| M1 | `oss/m1-config` | `internal/config` (typed, validated, versioned), `internal/org` profiles, `NOMISO_TIMEZONE`, Playable upgrade marker, golden files, DST tests |
| M1 | `oss/m1-license` | Apache-2.0 LICENSE and NOTICE, rights review, CONTRIBUTING, SECURITY, issue/PR templates, CHANGELOG |
| M1 | `oss/m1-site` | Original artwork in place of the fan art; no franchise references |
| M1 | `oss/m1-compose` | Root `Dockerfile`, `compose.yaml`, `.env.example`; CI compose smoke test with no paid account; release workflow (multi-arch images, CLI binaries, checksums, SBOM) |
| M2 | `oss/m2-pull` | No scheduled digest or meeting emails, no synthesis for them; start-up cleanup of queued notification jobs; on-demand `prepare_meeting` from a look-back window; docs and pages updated |
| M3 | `oss/m3-mail` | `NOMISO_MAIL_PROVIDER=smtp|resend|dev|disabled`, SMTP with TLS and auth |
| M3 | `oss/m3-admin` | Admin role, bootstrap command, invitations (single-use, expiring), disable/enable from the web, setup status page |
| M3 | `oss/m3-portability` | Consistent local backup and restore with verification; versioned JSON export and import |
| M3 | `oss/m3-cli-linux` | CLI on Linux: protected credential file, systemd user timer, `xdg-open`, doctor |
| M4 | `oss/m4-providers` | Provider registry: Anthropic and OpenAI, `NOMISO_LLM_PROVIDER`, per-kind models, capability status, no-model paths |
| M4 | `oss/m4-ollama-gemini` | Ollama and Gemini adapters |
| M5 | `oss/m5-hybrid` | Embedding provider interface, embeddings in SQLite, FTS + vector hybrid candidates, public held-out benchmark and scorer |
| M6 | `oss/m6-cloud` | Per-workspace isolated instances on one host: provisioning script and Compose template, quotas, isolation tests |
| M7 | `oss/docs` | README, configuration, architecture, deployment, connectors, restore guides; `examples/playable`; M0-era documents archived |

## Needs the owner

- Merging the license PR confirms the rights review.
- Replacement or confirmation of the remaining AI-generated site stills.
- Live model runs (Anthropic, OpenAI, Gemini) need keys on the machine that runs them; Ollama runs locally.
- Any step on the live server, including the upgrade to these PRs.
- Free-cloud launch: host, region, limits and opening registration.
