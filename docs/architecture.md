# How Nōmiso works

Nōmiso is one Go server, `nomisod`, with one SQLite file. Each teammate can also run the `nomiso` CLI on their computer. One installation serves one trusted team: everything shared is visible to everyone on it.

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

## One finding, start to finish

1. **Capture.** Alice says yes when Claude asks to share her chat. Claude calls the `sync_research` tool. The author is the signed-in person; the assistant cannot choose it. Entries from the CLI or the paste page arrive the same way, and every one passes the same checks, including a secret scan.
2. **Store.** The entry is saved in SQLite and is searchable at once. An entry is a finding, hypothesis, experiment result, decision or open question, with its author, kind and evidence.
3. **File.** If a model is set up, job `place` files the entry into a topic thread. Job `refresh` later rewrites that thread's cited summary, and job `review` looks for contradictions and duplicate work. Without a model, the entry stays searchable and unfiled.
4. **Retrieve.** Bob asks ChatGPT about the topic. ChatGPT calls `search_brain` or `get_team_context`. These reads use no model. Search is SQLite FTS5 (full-text search), optionally mixed with embeddings ([retrieval-benchmark.md](retrieval-benchmark.md)).
5. **Withdraw.** Alice can withdraw her entry at any time. One transaction deletes its text, search row and embedding. Thread summaries, links and insights that cited it drop it. The id stays as an empty tombstone.

## The parts of nomisod

Handlers are thin; the logic is in `internal/`.

| Part | What it does |
|---|---|
| Sign-in (`internal/signin`) | Email sign-in with a 6-digit code or a link. No passwords, no sign-up page. |
| OAuth server (`internal/oauth`) | OAuth 2.1 for Claude, ChatGPT and the CLI. Tokens are bound to `<public URL>/mcp`. |
| MCP endpoint (`internal/mcpserver`) | `/mcp`: the seven tools in [connectors.md](connectors.md). |
| Web pages (`internal/web`) | My page, paste, threads, team, insights, exports, About and `/admin`. |
| CLI API (`internal/api`) | `/api/me` and `/api/captures`, behind the same tokens as `/mcp`. |
| Admin (`internal/admin`) | `nomisod admin ...` on the server shell. |
| Jobs (`internal/jobs`) | One worker runs queued jobs, one at a time. A scheduler queues recurring jobs. Jobs survive a restart. |
| Store (`internal/store`) | All SQL. Numbered migrations run at start-up, in order. A failed migration stops nomisod before it listens. There is no downgrade. |

## The CLI

`nomiso` captures Claude Code and Codex sessions in repositories the person opted in. Hooks save the session on the computer. `nomiso flush`, run on a schedule, redacts secrets. The person's summariser (by default `claude -p`, Claude Code under their own login) turns the transcript into entries. The CLI redacts again and uploads them.

The summariser's provider receives the redacted transcript text. The Nōmiso server receives only the entries. Details: [cli.md](cli.md).

## Background jobs

| Job | When | What it sends to the model |
|---|---|---|
| `place` (`NOMISO_LLM_MODEL_PLACE`) | After an entry is shared, and at start-up for entries still unplaced | The new entry (title, body, detail, the assistant's thread hint), the open threads (title, objective, understanding) and the best-matching shared entries (title, body). With hybrid retrieval, also the entries nearest in meaning. |
| `refresh` (`NOMISO_LLM_MODEL_REFRESH`) | For each stale thread, queued nightly by `refresh_nightly`, or on demand (`nomisod admin refresh`) | One thread's objective, its shared entries (detail cut short), its previous understanding and the links between those entries. |
| `refresh_nightly` | Daily at 00:30, team time | Nothing. It queues `refresh` for every stale thread. |
| `review` (`NOMISO_LLM_MODEL_REVIEW`) | Daily at 02:00, team time, and on demand (`nomisod admin review`) | The titles and the start of the bodies of shared entries in threads. |
| `retention` | Every hour | Nothing. It deletes expired data: raw pasted text after at most 24 hours, drafts after 14 days, audit and usage rows after 180 days, old sign-in and OAuth rows. |
| `embed` | Every 5 minutes, only with `NOMISO_RETRIEVAL=hybrid` | Not the LLM. The title and body of each shared entry without a vector go to the embedding provider. |

Paste extraction (`NOMISO_LLM_MODEL_EXTRACT`) is a model call but not a job. When someone pastes a chat on the web page, the text goes to the LLM, which proposes entries. The person sees them and chooses what to share. Nothing is shared without that step.

A job with no model is off and sends nothing. Every LLM call goes through the daily token caps. Every answer is checked against the job's schema and the ids it was sent ([models.md](models.md)).

There is no scheduled email. The daily digest, the meeting brief email and the correction notice are retired. nomisod marks any such job left in an upgraded queue as failed and sends nothing. `prepare_meeting` builds a brief on request, from the database, with no model.

## Privacy boundary

What leaves the server, and when:

| Data | Goes to | When |
|---|---|---|
| Sign-in codes, links and invitations | The configured mailer | Always, for sign-in |
| Shared entries, as in the jobs table | The LLM provider | Only for jobs that have a model |
| Text pasted on the web page | The LLM provider | Only with an `extract` model, and only that person's paste |
| Title and body of every shared entry, and the text of every `search_brain` query | The embedding provider | Only with `NOMISO_RETRIEVAL=hybrid` |
| Client metadata requests | The client's own URL (such as `claude.ai`, `chatgpt.com`) | During OAuth; private addresses are refused |
| The whole database, drafts included | The Litestream replica (Cloudflare R2 in the `deploy/nomisod` kit) | Only with Litestream ([BACKUP.md](BACKUP.md)) |
| The whole database, drafts included | A file you choose, on the server | `nomisod admin backup` ([backup-restore.md](backup-restore.md)); you decide where it goes next |

Drafts and withdrawn entries never go to a model or an embedding provider. `place` skips an entry that is a draft or withdrawn. The store queries behind `refresh`, `review` and `embed` read shared entries only.

Text already sent to a provider before a withdrawal is under that provider's terms. Nōmiso cannot recall it. The paste box is the one path where text that is not yet shared goes to a model, and only when its author pastes it.

Backups are the exception to withdrawal. A backup is a copy of the whole database, drafts included. A backup taken before a withdrawal still holds the withdrawn text until that backup expires.

With no provider set up, nothing goes to a model. With Ollama on the same machine and no Litestream, no entry text leaves the machine.

The About page (`/about`) shows the original product's version of this table, which a test holds to [PRD.md](PRD.md) section 10.4. Where the two differ, this page follows the code.

## Cloud workspaces

The cloud kit (`deploy/cloud/`) runs several teams on one Docker host. Each workspace is a whole installation of its own: its own container, volume, database, network and public URL. A token from one workspace is refused by another. It is for supervised internal testing only. Details and isolation tests: [cloud.md](cloud.md).
