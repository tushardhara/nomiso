# Architecture

Nōmiso is one Go server, `nomisod`, with one SQLite file, and one CLI, `nomiso`, that runs on each teammate's computer. One installation serves one trusted team: everything shared is visible to everyone on it.

```
 Claude / ChatGPT        browser             nomiso CLI (macOS, Linux)
 (MCP connector)         (web pages)         Claude Code / Codex hooks
        |                     |                         |
        | /mcp + OAuth        | /signin, /, /admin ...  | /api (OAuth token)
        v                     v                         v
 +-------------------------------------------------------------+
 | nomisod                                                     |
 |  sign-in (email code)   OAuth server   MCP endpoint   web   |
 |  CLI API                job worker     scheduler            |
 +------------------------------+------------------------------+
                                |
                 SQLite (WAL): entries, threads, links, insights,
                 people, tokens, jobs, audit; FTS5 index;
                 entry embeddings (hybrid only)
                                |
     optional, outbound:  mail (SMTP or Resend)   LLM provider
                          embedding provider (hybrid only)
```

## nomisod

One process ([`cmd/nomisod`](../cmd/nomisod/main.go)). Handlers are thin; the logic is in `internal/`.

| Part | Package | What it does |
|---|---|---|
| Sign-in | `internal/signin` | Email sign-in: a 6-digit code or a link, sent by the configured mailer. No passwords, no sign-up page |
| OAuth server | `internal/oauth` | OAuth 2.1 for Claude, ChatGPT and the CLI: metadata, `/authorize` with PKCE S256, `/token`, `/register`. Tokens are bound to `<public URL>/mcp` |
| MCP endpoint | `internal/mcpserver` | `/mcp`: the seven tools in [connectors.md](connectors.md). Ordinary reads use no model |
| Web pages | `internal/web` | My page, paste, threads, team, insights, exports, About and `/admin` |
| CLI API | `internal/api` | `/api/me` and `/api/captures`, behind the same bearer tokens as `/mcp` |
| Admin | `internal/admin` | `nomisod admin ...` on the server shell: bootstrap, people, backup, restore, export, import, usage, seed, benchmark |
| Job worker | `internal/jobs` | One worker runs queued jobs, one at a time. Jobs survive a restart: a job left running goes back in the queue |
| Scheduler | `internal/jobs` | Queues recurring jobs. A restart neither repeats nor misses a period |
| Configuration | `internal/config`, `internal/org`, `internal/llm`, `internal/embed` | Environment variables, checked at start-up ([configuration.md](configuration.md)) |

## The store

`internal/store` owns all SQL. The database is one SQLite file in WAL mode. Numbered migrations in `internal/store/migrations/` run at start-up, in order; a failed migration stops nomisod before it listens. There is no downgrade.

- **Entries** are what people share: findings, hypotheses, experiment results, decisions and open questions, each with its author, kind and evidence. An entry is a draft (only its author sees it), shared or withdrawn. A withdrawn entry keeps its id as a tombstone, with no text.
- **Threads** group entries by topic, with a cited "understanding". **Links** and **insights** are proposals between entries until a person confirms them.
- **Search** is SQLite FTS5 over shared entries. With `NOMISO_RETRIEVAL=hybrid`, entry embeddings (migration 0014) are stored as BLOBs and compared in Go; FTS5 stays the fallback ([retrieval-benchmark.md](retrieval-benchmark.md)).
- **Backups:** `nomisod admin backup` and `restore` ([backup-restore.md](backup-restore.md)), or Litestream ([BACKUP.md](BACKUP.md)).

## The CLI

`nomiso` ([`cmd/nomiso`](../cmd/nomiso/main.go), `internal/cli`, [cli.md](cli.md)) captures Claude Code and Codex sessions in repositories the person opted in. Hooks spool the session on the computer. `nomiso flush`, run on a schedule, redacts secrets, has the configured summariser (by default `claude -p`, Claude Code under the person's own login) turn the transcript into entries, redacts again and uploads the entries. The summariser is a model call through the person's own account. Its provider receives the redacted transcript text; the Nōmiso server receives only the entries.

## Jobs

| Job kind | When | Model | What it sends to the model |
|---|---|---|---|
| `place` | after an entry is shared, and at start-up for entries still unplaced | `NOMISO_LLM_MODEL_PLACE` | The new entry (title, body, detail, the assistant's thread hint), the open threads (title, objective, understanding) and the best-matching shared entries (title, body); with hybrid retrieval, also the entries nearest in meaning |
| `refresh` | for each stale thread (one whose entries changed), queued nightly by `refresh_nightly` or on demand (`nomisod admin refresh`) | `NOMISO_LLM_MODEL_REFRESH` | One thread's objective, its shared entries (detail cut short), its previous understanding and the links between those entries |
| `refresh_nightly` | daily at 00:30, team time | none | Nothing. It queues `refresh` for every stale thread |
| `review` | daily at 02:00, team time, and on demand (`nomisod admin review`) | `NOMISO_LLM_MODEL_REVIEW` | The titles and the start of the bodies of shared entries in threads |
| `retention` | every hour | none | Nothing. It deletes expired data: raw pasted text after at most 24 hours, drafts after 14 days, audit and usage rows after 180 days, old sign-in and OAuth rows |
| `embed` | every 5 minutes, only with `NOMISO_RETRIEVAL=hybrid` | embedding model | Not to the LLM. The title and body of each shared entry without a vector go to the embedding provider |

One more model call is not a job: **paste extraction** (`NOMISO_LLM_MODEL_EXTRACT`). When someone pastes a chat on the web page, the pasted text goes to the LLM, which proposes entries. The person sees them and chooses what to share. Nothing is shared without that step.

A job kind with no model is off and sends nothing. The entry is still saved and searchable. Every LLM call goes through the daily token caps, and every answer is checked against the job's schema and the ids it was sent ([models.md](models.md)).

There is no scheduled email. The daily digest, the meeting brief email and the correction notice are retired: nomisod marks any such job left in an upgraded queue as failed, and sends nothing. `prepare_meeting` builds a brief on request, from the database, with no model.

## Privacy boundary

What leaves the server, and when:

| Data | Goes to | When |
|---|---|---|
| Sign-in codes, links and invitations | the configured mailer | always, for sign-in |
| Shared entries, as in the jobs table | the LLM provider | only for job kinds that have a model |
| Text pasted on the web page | the LLM provider | only with an `extract` model, and only that person's paste |
| Title and body of every shared entry, and the text of every `search_brain` query | the embedding provider | only with `NOMISO_RETRIEVAL=hybrid` |
| Client metadata requests | the client's own URL (such as `claude.ai`, `chatgpt.com`) | during OAuth; private addresses are refused |
| The whole database, drafts included | the Litestream replica (Cloudflare R2 in the `deploy/nomisod` kit) | only with Litestream ([BACKUP.md](BACKUP.md)) |
| The whole database, drafts included | a file you choose, on the server | `nomisod admin backup` ([backup-restore.md](backup-restore.md)); you decide where the file goes next |

**Drafts and withdrawn entries never go to a model or an embedding provider.** No LLM job and no embedding call reads them: `place` skips an entry that is a draft or withdrawn, and the store queries behind `refresh`, `review` and `embed` read shared entries only. A withdrawal deletes the entry's text, its search row and its embedding at once, and the thread understandings, links and insights that cited it drop it. Text already sent to a provider before a withdrawal is under that provider's terms; Nōmiso cannot recall it. The paste box is the one path where text that is not yet shared goes to a model, and only when its author pastes it.

Backups are the exception: a backup is a copy of the whole database, drafts included. A backup taken before a withdrawal still holds the withdrawn text until that backup expires ([backup-restore.md](backup-restore.md)).

With no provider configured, nothing goes to a model at all. With Ollama on the same machine and no Litestream, nothing leaves the machine but mail.

The About page (`/about`) shows the original product's version of this table, which a test holds to the historic PRD (section 10.4). Where the two differ, this page follows the code.

## Cloud workspaces

The cloud kit ([cloud.md](cloud.md), `deploy/cloud/`) runs several teams on one Docker host without changing this design: each workspace is a whole installation of its own. Status: supervised and for internal validation only. It is not a launched service, there is no public sign-up, and the owner must approve a budget before any public launch.

```
                  https://<id>.cloud.example.com
                               |
                 Caddy (wildcard certificate, one route per workspace)
                 /                          \
 nomiso-ws-<id-a>: nomisod           nomiso-ws-<id-b>: nomisod
 own volume, SQLite file,            own volume, SQLite file,
 own bridge network                  own bridge network
```

- **Per workspace:** its own `nomisod` container, volume, database and network; its own public URL, which is its OAuth issuer and MCP resource, so a token from one workspace is refused by another; its own admins and invitations; at most 5 people (`NOMISO_MAX_PEOPLE`); `NOMISO_HOSTED=1`, so no custom model endpoint.
- **Shared:** the machine, its kernel and Docker, the image, the proxy and the operator's env file (one mail sender and, if the owner pays for one, one model key). A shared machine is not a dedicated one.
- **The operator** creates, upgrades, exports and deletes workspaces with `deploy/cloud/workspace.sh`, and can read any volume.

How isolation is tested is in [cloud.md](cloud.md#isolation-tests).
