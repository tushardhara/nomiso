# Example: the Playable profile

Nōmiso was first built for Playable, a team of three founders. Their install still runs. Its texts are kept as an organization profile called `playable`, which any install can choose.

This folder holds no real host, address or secret.

## What the profile changes

| | `default` | `playable` |
|---|---|---|
| Who the texts name | The team in `NOMISO_ORG_NAME`, or "your team" | "the Playable team", "founder", "all three founders" |
| Background for assistants | `NOMISO_ORG_CONTEXT`, quoted | None; the texts are fixed |
| Time zone when `NOMISO_TIMEZONE` is empty | `UTC` | `Asia/Kolkata`, shown as "India time" |

The texts are the MCP server instructions and tool descriptions, the web pages and the paste-extraction prompt. Everything else is the same in both profiles: features, limits and privacy.

The Playable texts are kept word for word. Golden files pin them: `internal/mcpserver/testdata/playable_*.golden`, `internal/web/testdata/playable_*.golden` and `internal/extract/testdata/playable_prompt.golden`.

## Turn it on

On a new install:

1. Set `NOMISO_PROFILE=playable`.
2. Leave `NOMISO_ORG_NAME` and `NOMISO_ORG_CONTEXT` empty. nomisod refuses to start if either is set with this profile.
3. Leave `NOMISO_TIMEZONE` empty for India time, or set another zone.
4. Restart nomisod. The start-up log says `profile playable`.

## Go back to the default

1. Set `NOMISO_PROFILE=default`.
2. Optionally set `NOMISO_ORG_NAME`, `NOMISO_ORG_CONTEXT` and `NOMISO_TIMEZONE`.
3. Restart nomisod.

The variable overrides the database marker described below. Your data does not change. Remove the variable to go back.

## How the original install upgrades

The Playable server runs the `deploy/nomisod` kit ([DEPLOY.md](../../docs/DEPLOY.md)). Its `config.env` and `secrets.env` were written before profiles, mail providers and AI providers existed. It upgrades with no change to either file:

- Profile. Migration 0012 writes a marker, `profile=playable`, into a database that already had people. With `NOMISO_PROFILE`, `NOMISO_ORG_NAME`, `NOMISO_ORG_CONTEXT` and `NOMISO_TIMEZONE` all unset, nomisod reads the marker. The start-up log says `profile playable (from database)`, and the time zone is `Asia/Kolkata`.
- Mail. `NOMISO_MAIL_PROVIDER` is unset, and `RESEND_API_KEY` and `NOMISO_MAIL_FROM` are set, so Resend is chosen as before.
- AI. `NOMISO_LLM_PROVIDER` is unset and `ANTHROPIC_API_KEY` is set, so the Claude API is used, with the same `NOMISO_LLM_MODEL_*` models and caps.
- Digest. The scheduled digest and meeting-brief emails stop. Queued digest jobs are marked failed at the first start, and nothing is sent. `NOMISO_LLM_MODEL_DIGEST` and `NOMISO_LLM_DAILY_TOKENS_DIGEST`, if still set, only log a warning. Remove them. `prepare_meeting` builds the brief on request instead.

`TestUpgradeKeepsPlayable` in `cmd/nomisod/main_test.go` checks this with settings shaped like the live install's.

To upgrade it:

1. Take a backup ([backup-restore.md](../../docs/backup-restore.md)).
2. Remove the two digest variables from `config.env`, if present.
3. Build and load the new image, and start it ([DEPLOY.md](../../docs/DEPLOY.md), "New version").
4. Check the start-up log for `profile playable (from database)` and `time zone Asia/Kolkata`.
5. Make one founder an admin, so people can be invited from `/admin`: `docker compose exec nomisod nomisod admin person admin <name>` ([admin.md](../../docs/admin.md)).

## The example settings file

[`env.example`](env.example) is the settings file of a Playable-style install, in the `config.env` format of `deploy/nomisod`. Values are empty, as in every example in this repository. The comments say what goes where. Every variable is described in [configuration.md](../../docs/configuration.md).
