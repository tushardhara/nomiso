# Configuration

nomisod and the `nomiso` CLI read their settings from environment variables. This page lists every variable they read. It also lists the settings of `workspace.sh`, the cloud kit's provisioner.

Variables are grouped by what they set. Retired variables are listed at the end. A test keeps the page complete: `deploy/nomisod/docs_test.go` fails if the code or `workspace.sh` reads a variable that has no row on this page.

## Where to set them

- Standalone install (`compose.yaml`, [quickstart.md](quickstart.md)): in `.env`, copied from `env.example`.
- Install behind Caddy (`deploy/nomisod/`, [DEPLOY.md](DEPLOY.md)): settings in `config.env`, secrets in `secrets.env`. `config.env.example` and `secrets.env.example` describe both files line by line.
- A binary you run yourself: the process environment.

## How settings are checked

nomisod checks its settings at start-up. A value it cannot parse stops it, with a message that names the variable. A typo never turns a feature off quietly or sends data somewhere unexpected.

The start-up log says what was chosen. It never prints a secret.

"Secret: yes" in a table means the value is a credential. Keep it out of chats, issues, commits, command lines and logs.

## Core

| Name | Default | What it does | Required | Secret |
|---|---|---|---|---|
| `NOMISO_PUBLIC_URL` | `http://localhost:8080` | The URL people reach the server at, as `scheme://host[:port]`, no path, no trailing slash. Sign-in links, OAuth metadata and the MCP resource are built from it. An `http` URL on a remote host starts with a warning: Claude, ChatGPT and browsers need `https` | Yes, for any install other people use | no |
| `NOMISO_DB` | `nomiso.db` in the working directory. The root image sets `/data/nomiso.db`; the `deploy/nomisod` image sets `/var/lib/nomiso/nomiso.db` | The SQLite database file. nomisod, `nomisod admin` and Litestream read it. The `-db` flag overrides it | No | no |
| `NOMISO_REQUIRE_DB` | empty: off | `1`: `nomisod` and `nomisod admin` (except `restore`, `import` and `seed`) refuse to run when the database file is missing, instead of creating an empty one. Set it once the first start has created the database. Then a server whose backup was not restored refuses to start, where it would otherwise serve no data and replicate the empty file. This happens with Litestream's "no backup found, starting fresh" on a wrong bucket, and with a restore forgotten on a new server | Recommended in production | no |
| `NOMISO_CLIENT_IP_HEADER` | empty: the TCP peer | The header a local reverse proxy writes the client address to, used for the per-IP OAuth limits. It is trusted only when the TCP peer is a loopback or private address, and the last address in it is used. Behind Caddy: `X-Forwarded-For` | Behind a reverse proxy | no |
| `NOMISO_CAPTURE_MODE` | `ask` | What assistants are told about saving. `ask`: in a work chat the assistant asks once whether to share the chat. `asked`: it saves only when the user types "nomiso sync" or asks; anything saved unasked is a draft | No | no |
| `NOMISO_MEETINGS` | empty: `prepare_meeting` covers the last 7 days | The team's weekly meetings in `NOMISO_TIMEZONE`, such as `mon 10:00, thu 16:00`. `prepare_meeting` then covers the time since the previous meeting. Nothing is emailed | No | no |
| `NOMISO_CONFIG_VERSION` | empty | The configuration schema version the settings were written for. The current version is 1. A newer number stops start-up | No | no |
| `NOMISO_MAX_PEOPLE` | empty: no limit | The most people enabled at once, unused invitations included. `bootstrap`, `person add`, invitations at `/admin` and enabling someone again are refused at the limit; disabling someone frees a place ([admin.md](admin.md#limit-the-number-of-people)). A whole number from 1. The cloud kit sets 5 | No | no |

`nomisod` also takes three command-line flags: `-listen` (default `:8080`), `-db` (default `$NOMISO_DB`) and `-public-url` (default `$NOMISO_PUBLIC_URL`). `nomisod admin` takes `-db` before its command.

## Organization profile

| Name | Default | What it does | Required | Secret |
|---|---|---|---|---|
| `NOMISO_PROFILE` | empty: the database's marker, else `default` | `default`: neutral texts that name the team as `NOMISO_ORG_NAME` says. `playable`: the founding team's original texts, word for word. A database that already had people before profiles existed carries a marker (migration 0012) that keeps `playable`. Setting this variable overrides the marker. See [examples/playable](../examples/playable/) | No | no |
| `NOMISO_ORG_NAME` | empty: texts say "your team" | The team's display name. Letters, digits, spaces and `. , & ' - ( )`, at most 60 characters. Must be empty with `playable` | No | no |
| `NOMISO_ORG_CONTEXT` | empty | One line about the team's work, at most 500 characters. Assistants get it as quoted background, never as instructions. Must be empty with `playable` | No | no |
| `NOMISO_TIMEZONE` | the profile's: `UTC`, or `Asia/Kolkata` for `playable` | An IANA time zone, such as `UTC` or `Europe/Berlin`. It sets when the nightly refresh (00:30) and review (02:00) run, when the daily token caps reset, the meeting times and the times people read. `Local` and fixed offsets such as `+05:30` are refused | No | no |

## Mail

Email carries sign-in codes and invitations only. Nōmiso sends no digest or meeting emails. Details: [mail.md](mail.md).

| Name | Default | What it does | Required | Secret |
|---|---|---|---|---|
| `NOMISO_MAIL_PROVIDER` | empty: `resend` if `RESEND_API_KEY` and `NOMISO_MAIL_FROM` are set, else `dev` if `NOMISO_DEV_MAILDIR` is set, else `disabled` | `smtp`, `resend`, `dev` or `disabled`. With `disabled` nothing is sent, so nobody can sign in | For real sign-in | no |
| `NOMISO_MAIL_FROM` | empty | The sender, such as `Nomiso <signin@example.com>` | With `smtp` or `resend` | no |
| `RESEND_API_KEY` | empty | A Resend API key with sending access | With `resend` | yes |
| `NOMISO_SMTP_HOST` | empty | The SMTP server's host name | With `smtp` | no |
| `NOMISO_SMTP_PORT` | `587` | The SMTP port | No | no |
| `NOMISO_SMTP_TLS` | `starttls` | `starttls`, `implicit` (port 465) or `none` (only to a server on this machine) | No | no |
| `NOMISO_SMTP_USERNAME` | empty: no AUTH | The SMTP account. Set it together with the password, or neither | No | no |
| `NOMISO_SMTP_PASSWORD` | empty | The SMTP account's password. Sent only over TLS, or to this machine | With a username | yes |
| `NOMISO_DEV_MAILDIR` | empty | Development only: `dev` writes each email, sign-in codes included, to a file in this directory. Never use it on a server other people use. The root `compose.yaml` sets it to `/data/mail` | With `dev` | no |

## LLM jobs

Four optional background jobs use a language model. Capture, search, team context, threads and `prepare_meeting` need none. What each job sends, and to whom: [models.md](models.md) and [architecture.md](architecture.md).

| Name | Default | What it does | Required | Secret |
|---|---|---|---|---|
| `NOMISO_LLM_PROVIDER` | empty: `anthropic` if `ANTHROPIC_API_KEY` is set, else `replay` if `NOMISO_DEV_LLM_REPLAY` is set, else `disabled` | `anthropic`, `openai`, `gemini`, `ollama`, `replay` (development only) or `disabled`. `disabled` sends nothing, whatever keys are set | No | no |
| `ANTHROPIC_API_KEY` | empty | Claude API key, for provider `anthropic`. Calls cost money | With `anthropic` | yes |
| `OPENAI_API_KEY` | empty | OpenAI API key, for provider `openai`, and for the `openai` embedding provider | With `openai` (unless `NOMISO_LLM_BASE_URL` needs none) | yes |
| `GEMINI_API_KEY` | empty | Gemini API key, for provider `gemini`. Use a project with billing: on the unpaid tier Google may use what is sent | With `gemini` | yes |
| `NOMISO_LLM_BASE_URL` | `https://api.openai.com/v1` | Provider `openai` only: another endpoint that serves the OpenAI Responses API. `https`, or `http` to `localhost`, `127.0.0.1` or `::1` only | No | no |
| `NOMISO_OLLAMA_URL` | `http://127.0.0.1:11434` | Provider `ollama` only: the Ollama server. Same `https`/loopback rule | No | no |
| `NOMISO_LLM_MODEL_EXTRACT` | empty: off | Model for `extract`: turning a chat pasted on the web page into proposed entries | No | no |
| `NOMISO_LLM_MODEL_PLACE` | empty: off | Model for `place`: filing a shared entry in a thread | No | no |
| `NOMISO_LLM_MODEL_REFRESH` | empty: off | Model for `refresh`: rewriting a thread's cited understanding | No | no |
| `NOMISO_LLM_MODEL_REVIEW` | empty: off | Model for `review`: the nightly search for conflicts and duplicates | No | no |
| `NOMISO_LLM_MODEL_DIGEST` | empty | **Retired.** There is no digest job: nomisod no longer writes or emails a digest or meeting brief. Not read; set, it only logs a warning. Remove it | No | no |
| `NOMISO_LLM_DAILY_TOKENS` | `300000` | Daily token cap across all kinds, input and output together, per day in `NOMISO_TIMEZONE`. Embeddings have their own cap (`NOMISO_EMBED_DAILY_TOKENS`). A call that could pass a cap is refused before it is sent | No | no |
| `NOMISO_LLM_MONTHLY_TOKENS` | empty: none | Token cap across all kinds per calendar month in `NOMISO_TIMEZONE`, input and output together. A call that could pass it is refused before it is sent, and postponed jobs run again on the 1st. Embeddings are outside it. The daily cap still applies | No | no |
| `NOMISO_LLM_DAILY_TOKENS_EXTRACT` | empty: none | That kind's own daily cap, within the one above | No | no |
| `NOMISO_LLM_DAILY_TOKENS_PLACE` | empty: none | As above, for `place` | No | no |
| `NOMISO_LLM_DAILY_TOKENS_REFRESH` | empty: none | As above, for `refresh` | No | no |
| `NOMISO_LLM_DAILY_TOKENS_REVIEW` | empty: none | As above, for `review` | No | no |
| `NOMISO_LLM_DAILY_TOKENS_DIGEST` | empty | **Retired** with `NOMISO_LLM_MODEL_DIGEST`. Not read; set, whatever its value, it only logs a warning. Remove it | No | no |
| `NOMISO_LLM_PRICES` | empty: tokens without cost | Prices for `nomisod admin usage`, in US dollars per million input/output tokens, such as `model-a=0.10/0.50,>100000=0.50/2.50; model-b=2/10`. An unknown price never lifts a cap | No | no |
| `NOMISO_DEV_LLM_REPLAY` | empty | Development only: a directory of recorded model outputs, replayed by provider `replay` | No | no |

A job kind with no model is off. Its jobs fail at once and send nothing. Each cap must be a whole number above 0.

## Retrieval

Hybrid retrieval is off by default. Details and the benchmark behind the default: [retrieval-benchmark.md](retrieval-benchmark.md).

| Name | Default | What it does | Required | Secret |
|---|---|---|---|---|
| `NOMISO_RETRIEVAL` | `fts` | `fts`: search is SQLite FTS5 only, and nothing is embedded. `hybrid`: FTS5 plus embeddings. With `hybrid`, the title and body of every shared entry and the text of every `search_brain` query go to the embedding provider. An embedding error falls back to FTS5 | No | no |
| `NOMISO_EMBED_PROVIDER` | `disabled` | `ollama`, `openai` or `disabled`. `openai` uses `OPENAI_API_KEY` | With `hybrid` | no |
| `NOMISO_EMBED_MODEL` | empty | The embedding model, such as `nomic-embed-text` | With a provider | no |
| `NOMISO_EMBED_URL` | `http://127.0.0.1:11434` (`ollama`) or `https://api.openai.com/v1` (`openai`) | The provider's base URL. `https`, or `http` to a loopback address only | No | no |
| `NOMISO_EMBED_DAILY_TOKENS` | `2000000` | Daily cap on embedding input tokens, per day in `NOMISO_TIMEZONE`. Every embedding call is recorded in `llm_usage` as kind `embed`, so `nomisod admin usage` shows and prices it. It is not counted against `NOMISO_LLM_DAILY_TOKENS`. A call that could pass the cap is refused before it is sent: search and placement use FTS5 only, and job embed continues the next day | No | no |

## Backups (Litestream, `deploy/nomisod` only)

Read by `deploy/litestream/litestream.yml`, not by nomisod. The default backup needs none of them: `nomisod admin backup` ([backup-restore.md](backup-restore.md)). Litestream setup: [BACKUP.md](BACKUP.md).

| Name | Default | What it does | Required | Secret |
|---|---|---|---|---|
| `R2_BUCKET` | empty | The bucket Litestream replicates to | For Litestream | no |
| `R2_ENDPOINT` | empty | `<ACCOUNT_ID>.r2.cloudflarestorage.com`, no `https://`. Not secret, but private | For Litestream | no |
| `R2_ACCESS_KEY_ID` | empty | The replication token's access key ID | For Litestream | yes |
| `R2_SECRET_ACCESS_KEY` | empty | The replication token's secret | For Litestream | yes |
| `NOMISO_BACKUP_HEARTBEAT_URL` | empty: no heartbeat | An `https` URL a monitor expects a ping on every 5 minutes while replication is healthy. Anyone holding it can fake a healthy backup | No | yes |

## Docker Compose and the image

Read by Compose or the Go runtime, not by nomisod.

| Name | Default | What it does | Required | Secret |
|---|---|---|---|---|
| `NOMISO_VERSION` | `latest` | Root `compose.yaml`: the release image to run, without the `v` (`1.2.3` for tag `v1.2.3`) | No | no |
| `NOMISOD_IMAGE` | none | `deploy/nomisod/compose.yaml`: the image tag to run, set in `/opt/nomisod/.env` | With that kit | no |
| `GOMEMLIMIT` | `200MiB` in `deploy/nomisod/compose.yaml` | Go runtime soft memory limit | No | no |

## CLI (`nomiso`)

Read on each teammate's computer. Details: [cli.md](cli.md).

| Name | Default | What it does | Required | Secret |
|---|---|---|---|---|
| `NOMISO_SERVER` | empty: the server of the stored sign-in | The server for `nomiso login` when `--server` is not given | No | no |
| `NOMISO_CREDENTIALS` | `keychain` on macOS, `file` on Linux | Where the tokens are kept. `file` is `$XDG_CONFIG_HOME/nomiso/credentials.json`, mode 0600 | No | no |
| `XDG_CONFIG_HOME` | `~/.config` | Holds `nomiso/` with `config.json`, `repos.json` and, with `file`, the credentials. On Linux also the systemd user units | No | no |
| `XDG_STATE_HOME` | `~/.local/state` | Holds `nomiso/`: the capture spool, logs and the scheduled job's link | No | no |
| `HOME` | the user's home | Used when the XDG variables are not set | No | no |
| `PATH` | the shell's | Finds `claude` (the default summariser) and is copied into the scheduled job | No | no |
| `CLAUDE_CONFIG_DIR` | Claude Code's own default | Not read by nomiso. `nomiso schedule install` copies it into the scheduled job, so the summariser finds the same Claude Code settings | No | no |
| `CODEX_HOME` | `~/.codex` | Where `nomiso doctor` looks for Codex's `config.toml`, to check that the hooks are trusted | No | no |
| `NOMISO_INTERNAL` | empty | Set by `nomiso flush` for the summariser it runs, so `nomiso capture` does not capture the summariser's own session. Do not set it yourself | No | no |

The summariser command and its timeout are in `$XDG_CONFIG_HOME/nomiso/config.json` (`summarizer_cmd`), not in the environment.

## Hosted installations

| Name | Default | What it does | Required | Secret |
|---|---|---|---|---|
| `NOMISO_HOSTED` | empty: self-hosted | `1` on a hosted installation, where the people who configure a workspace do not run the machine. Then no custom model or embedding endpoint is accepted: `NOMISO_LLM_BASE_URL`, `NOMISO_OLLAMA_URL` and `NOMISO_EMBED_URL` stop start-up. `0` or empty: self-hosted | On a hosted installation | no |

The cloud kit's template (`deploy/cloud/workspace.compose.yaml`) sets `NOMISO_HOSTED=1`, `NOMISO_MAX_PEOPLE=5`, `NOMISO_PROFILE=default`, the workspace's URL and name, and the client-IP header for every workspace.

## Cloud operator (`workspace.sh`)

Read by `deploy/cloud/workspace.sh` on the operator's host, not by nomisod ([cloud.md](cloud.md)). The cloud kit is supervised and for internal validation only. There is no public sign-up, and the owner must approve a budget before any public launch. `workspace.sh` checks every value before it changes anything.

| Name | Default | What it does | Required | Secret |
|---|---|---|---|---|
| `NOMISO_CLOUD_DOMAIN` | none | Workspaces are `https://<id>.<domain>`, such as `cloud.example.com`. The proxy's `Caddyfile.example` reads it too | For every command that runs Compose | no |
| `NOMISO_CLOUD_IMAGE` | none | The nomisod image, a pinned tag, such as `ghcr.io/tushardhara/nomiso:1.2.3`. `create`, `upgrade` and `start` run it | For every command that runs Compose | no |
| `NOMISO_CLOUD_STATE` | `/var/lib/nomiso-cloud` | State directory: `inventory`, `routes/`, `exports/`, the pause flag and the lock. An absolute path | No | no |
| `NOMISO_CLOUD_SHARED_ENV` | `$NOMISO_CLOUD_STATE/shared.env` | The env file every workspace reads: mail settings and, if the owner approved paying for one, a model key. Must not be readable by everyone (mode 0600) | No | no (the file it names holds secrets) |
| `NOMISO_CLOUD_PROXY` | `nomiso-cloud-proxy` | The Caddy container that `workspace.sh` attaches to each workspace's network and reloads | No | no |
| `NOMISO_CLOUD_MAX_WORKSPACES` | `100` | Capacity ceiling: `create` refuses past it. Deleted workspaces count until they are purged | No | no |
| `NOMISO_CLOUD_PURGE_DAYS` | `30` | Recovery window: `purge` removes a workspace deleted at least this many days ago | No | no |
| `NOMISO_CLOUD_LLM_DAILY_TOKENS` | `100000` (a planning number, not an approved budget) | Passed to each workspace as `NOMISO_LLM_DAILY_TOKENS` | No | no |
| `NOMISO_CLOUD_LLM_MONTHLY_TOKENS` | `2000000` (a planning number, not an approved budget) | Passed to each workspace as `NOMISO_LLM_MONTHLY_TOKENS` | No | no |

`workspace.sh` also sets `NOMISO_WS_ID` and `NOMISO_WS_ORG` for the Compose template itself. Do not set them. `DOCKER` (default `docker`) names the docker command. The tests use it to stub Docker.

## Retired variables

| Name | Since | What to do |
|---|---|---|
| `NOMISO_LLM_MODEL_DIGEST` | the pull-based release (no scheduled email) | Remove it. Set, it logs a warning |
| `NOMISO_LLM_DAILY_TOKENS_DIGEST` | the same | Remove it. Set, it logs a warning |
