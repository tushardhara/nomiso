# Example: the Playable profile

Nōmiso was first built for Playable, a three-founder team. Their installation still runs, and its texts are kept as an organization profile, `playable`. This folder shows how that profile is chosen and how the original install keeps working after an upgrade. It holds no real host, address or secret.

## What the profile changes

| | `default` profile | `playable` profile |
|---|---|---|
| Who the texts name | the team in `NOMISO_ORG_NAME`, or "your team" | "the Playable team", "founder", "all three founders" |
| Background for assistants | `NOMISO_ORG_CONTEXT`, quoted | none; the texts are fixed |
| Time zone when `NOMISO_TIMEZONE` is empty | `UTC` | `Asia/Kolkata`, shown as "India time" |

The texts are the MCP server instructions and tool descriptions, the web pages and the paste-extraction prompt. The Playable ones are kept word for word and pinned by golden files: `internal/mcpserver/testdata/playable_*.golden`, `internal/web/testdata/playable_*.golden` and `internal/extract/testdata/playable_prompt.golden`. Everything else (features, limits, privacy) is the same in both profiles.

## The original install: upgrade with nothing changed

The Playable server runs the `deploy/nomisod` kit ([docs/DEPLOY.md](../../docs/DEPLOY.md)). Its `config.env` and `secrets.env` were written before profiles, mail providers and LLM providers existed. It upgrades with no change to either file:

- **Profile.** Migration 0012 writes a marker into a database that already had people: `profile=playable`. With `NOMISO_PROFILE`, `NOMISO_ORG_NAME`, `NOMISO_ORG_CONTEXT` and `NOMISO_TIMEZONE` all unset, nomisod reads the marker. The start-up log says `profile playable (from database)` and the time zone is `Asia/Kolkata`.
- **Mail.** `NOMISO_MAIL_PROVIDER` is unset, and `RESEND_API_KEY` and `NOMISO_MAIL_FROM` are set, so Resend is chosen as before.
- **LLM.** `NOMISO_LLM_PROVIDER` is unset and `ANTHROPIC_API_KEY` is set, so the Claude API is used, with the same `NOMISO_LLM_MODEL_*` models and caps.
- **Digest.** The scheduled digest and meeting-brief emails stop. Queued digest jobs are marked failed at the first start and nothing is sent. `NOMISO_LLM_MODEL_DIGEST` and `NOMISO_LLM_DAILY_TOKENS_DIGEST`, if still set, only log a warning; remove them. `prepare_meeting` builds the brief on request instead.

`cmd/nomisod/main_test.go` (`TestUpgradeKeepsPlayable`) checks this with an environment shaped like the live one.

Take a backup before the upgrade ([docs/backup-restore.md](../../docs/backup-restore.md)). Then:

1. Remove the two digest variables from `config.env`, if present.
2. Build and load the new image, and start it ([docs/DEPLOY.md](../../docs/DEPLOY.md), "New version").
3. Check the start-up log for `profile playable (from database)` and `time zone Asia/Kolkata`.
4. Make one founder an admin, so people can be invited from `/admin`: `docker compose exec nomisod nomisod admin person admin <name>` ([docs/admin.md](../../docs/admin.md)).

## A new install with the Playable texts

A fresh database has no marker, so it gets the `default` profile. To use the Playable texts on a new install, set `NOMISO_PROFILE=playable` and leave `NOMISO_ORG_NAME` and `NOMISO_ORG_CONTEXT` empty: nomisod refuses to start if either is set with this profile. Leave `NOMISO_TIMEZONE` empty for India time, or set another zone.

## Leaving the Playable profile

Set `NOMISO_PROFILE=default` and, optionally, `NOMISO_ORG_NAME`, `NOMISO_ORG_CONTEXT` and `NOMISO_TIMEZONE`. The variable overrides the database marker; the data is unchanged. Remove the variable to go back.

## The example file

[`env.example`](env.example) is the settings file of a Playable-style install, in the `config.env` format of `deploy/nomisod`. Values are empty, as in every example in this repository; the comments say what goes where. Every variable is described in [docs/configuration.md](../../docs/configuration.md).
