# Export format

Nōmiso exports data as JSON, in two scopes:

| Scope | Made by | Holds | Import |
|---|---|---|---|
| `team` | `nomisod admin export -out FILE.json` (server shell) | everything the team can see: people, shared entries, withdrawn entries as text-free tombstones, threads, thread history, links, insights, install settings | `nomisod admin import -in FILE.json [-db TARGET]`, into a new or empty database only |
| `personal` | a signed-in person, from My page: `/me/export.json` (and `/me/export.md` to read) | that person's own entries, **drafts included**, with their captures and threads | not importable |

A team export is portable data. It is not a complete copy of the server. For a complete copy (sign-in state, digests, audit log, usage, job queue and the withdrawal guard below), use a backup: [backup-restore.md](backup-restore.md).

**Both files hold personal data**: names, email addresses and research text. Store and send them like the database itself. `nomisod admin export` creates its file with mode 0600 and never overwrites one; the personal export is a browser download, saved wherever the browser saves it.

The code is `internal/store/export.go`. `TestExportCoversEveryColumn` (`internal/admin/export_test.go`) fails when a table or column is added that is neither exported nor listed below as left out, so the format and this page change together.

## Envelope

```json
{
  "format": "nomiso-export",
  "version": 1,
  "scope": "team",
  "exported_at": "2026-12-15T10:00:00.000Z",
  "schema_version": 12,
  ...
}
```

- `format` is always `nomiso-export`.
- `version` is the format version, 1 here. A change an older importer would misread raises it. Import refuses a version it does not know, and refuses a field it does not know rather than drop it.
- `schema_version` is the database migration the data came from. It is informational: import writes into the importing binary's schema.
- Every time is UTC, fixed width, `2006-01-02T15:04:05.000Z`. Optional values are `null`, never left out. Lists are `[]` when empty.
- People are named by `name` (unique, `[a-z0-9-]`) wherever an entry or capture refers to one.

## Team export

### `people`

| Field | |
|---|---|
| `id` | kept on import |
| `name`, `email` | the sign-in address |
| `disabled` | `true` if `nomisod admin person disable` was run |
| `last_seen` | time or `null` |
| `created` | time |

No credential of any kind: see [Left out](#left-out).

### `captures`

One per sync, paste or hook chunk that has at least one exported entry.

| Field | |
|---|---|
| `id` | kept on import |
| `author` | person name |
| `source` | `claude-chat`, `chatgpt`, `claude-code`, `codex`, `web-paste` or `cli` |
| `source_ref` | chat title, or repository and session; `null` once no live entry of the capture is left |
| `consent` | `explicit`, `standing` or `none` |
| `conversation_key` | the assistant's id for the chat, or `null` |
| `created` | time |

### `entries`

Shared entries, and withdrawn entries that had been shared. **No drafts**, and no entry deleted while still a draft.

| Field | |
|---|---|
| `id`, `capture_id` | kept on import |
| `author` | person name |
| `kind` | `finding`, `hypothesis`, `experiment`, `decision` or `question` |
| `evidence` | `ai_suggestion`, `external_claim`, `observation` or `tested` |
| `title`, `body` | text; `""` when withdrawn |
| `detail` | text or `null`; always `null` when withdrawn |
| `status` | `shared` or `withdrawn` |
| `confirmed_by` | person name who confirmed a decision, or `null` |
| `resolved` | a question marked resolved |
| `superseded_by` | id of the entry that replaced it, or `null`; a replacement that is not in the export (a draft) is `null` |
| `thread_id` | or `null` |
| `created`, `shared_at`, `placed_at` | times; `placed_at` is when job place decided where the entry belongs, `null` if not yet |

A withdrawn entry is a tombstone: its id, author, kind, evidence, times and thread stay, so citations of it still resolve to "withdrawn"; its text is gone, in the database and in the file.

### `threads`

`id`, `title`, `objective`, `state` (`active`, `blocked`, `resolved`, `dormant`), `understanding_md` (the current understanding; each claim cites entry ids like `[#12]`), `stale` (waiting for job refresh), `last_activity`, `created`.

### `thread_revisions`

Earlier understandings: `thread_id`, `rev` (from 1 per thread), `understanding_md`, `created` (when it was replaced).

### `links`

Links whose two entries are both in the export: `id`, `from_entry`, `to_entry`, `relation` (`supports`, `contradicts`, `duplicates`, `supersedes`, `related`), `origin` (`human`, `ai`), `state` (`proposed`, `confirmed`, `dismissed`), `note` (or `null`), `created`.

### `insights`

Insights that cite only exported entries: `id`, `kind` (`overlap`, `conflict`, `gap`, `discuss`), `body`, `entry_ids`, `thread_ids` (arrays of ids), `feedback` (`useful`, `not_useful` or `null`), `dismissed`, `created`.

### `install_settings`

`key`, `value`, `note`, `set_at`. Today this is the organization profile marker (`profile`).

## Personal export

```json
{
  "format": "nomiso-export", "version": 1, "scope": "personal",
  "exported_at": "...", "schema_version": 12,
  "person":   { ...one person, as above... },
  "captures": [ ...that person's captures... ],
  "entries":  [ ...all of that person's entries: draft, shared, withdrawn... ],
  "threads":  [ ...the threads those entries are in... ]
}
```

Fields are those of the team export. `status` can also be `draft`. The Markdown download (`/me/export.md`) lists the same entries by status for reading.

## Left out

| Table or column | Why |
|---|---|
| `credentials` | CLI tokens, OAuth access and refresh tokens and web sessions, stored as hashes. Never portable: everyone signs in again after an import, and separate OAuth credentials (assistant connectors, CLI logins) must be reissued after migration |
| `signins`, `oauth_codes` | pending sign-ins and authorization codes: short-lived hashes |
| `oauth_clients` | connector registrations for this server's URL; clients register again |
| `digests` | emailed summaries, derived from entries; kept by a backup |
| `jobs` | the background queue. After an import, `nomisod` queues job place for shared entries not yet placed at its next start, and stale threads are refreshed by the nightly run |
| `llm_usage`, `audit` | operational records (cost, who did what), kept 180 days; kept by a backup |
| `schema_migrations` | the importing binary's own |
| `captures.idempotency_key` | the retry key of a request; for an assistant's sync it is a hash of the request's text, so it could confirm a guess about a withdrawn entry. Import gives each capture `import:<id>`, which no client sends |
| `captures.raw_text` | a pasted chat, deleted after extraction or within 24 hours |
| `captures.result` | ids a repeated request answers with; tied to the idempotency key |
| `entries.dedupe_salt`, `dedupe_hash`, `dedupe_hash_corrected` | the salted hash behind "withdrawn stays withdrawn" (an assistant's later sync from the same chat cannot save a withdrawn entry again). **After an import, a sync from a chat that predates the export can save a withdrawn entry again as a new entry.** The author withdraws it again. A backup keeps the guard |
| `threads.refresh_seen` | digests of the entries the last refresh read; job refresh rebuilds it at its next run of the thread |
| drafts, and links and insights that touch one | a draft is only its author's (open-source PRD section 3: drafts never reach other people's search, AI jobs or export). The author's personal export holds them |
