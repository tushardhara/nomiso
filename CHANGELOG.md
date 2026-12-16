# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). No release has been tagged yet.

## [Unreleased]

### Added

- Apache License 2.0 (`LICENSE`) and a `NOTICE` file for the open-source release. The bundled three.js (MIT), Outfit font (OFL-1.1) and product logos keep their own terms.
- Rights review for the release (`docs/oss/rights-review.md`): contributors, dependency licenses, bundled assets and the owner's open items.
- Community files: `CONTRIBUTING.md`, `SECURITY.md`, issue templates and a pull request template.
- Guides for self-hosting a team server (`docs/self-host.md`) and for upgrading, rolling back and removing an install (`docs/upgrade.md`).
- An "Install with an AI agent" prompt in the README, with rules for coding agents in `AGENTS.md`.

### Changed

- Task-based documentation. The README, quickstart, connector, CLI, admin and architecture guides were rewritten in short sentences. The README and quickstart are about half as long. Upgrades, self-hosting and versions moved to their own pages.
- `docs/production-readiness.md` is now a public project status page. `docs/cloud-readiness.md` was merged into `docs/cloud.md`.

### Removed

- Build history that users do not need: the first feasibility experiment (`m0/`, `m0-results/`, `deploy/vps/`, `docs/HOSTING.md`), finished plans and prompts (`docs/archive/`, `docs/prompts/`, `docs/oss/baseline.md`, `docs/oss/plan.md`), `docs/M1-notes.md` and design-tool notes (`.tastemaker/`). They remain in the git history, and code comments link to them at commit 2d8426a.

[Unreleased]: https://github.com/tushardhara/nomiso/commits/main
