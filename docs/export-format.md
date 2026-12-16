# Export format

Nōmiso exports data as JSON, in two scopes:

| Scope | Made by | Holds | Import |
|---|---|---|---|
| `team` | `nomisod admin export -out FILE.json` (server shell) | everything the team can see: people, shared entries, withdrawn entries as text-free tombstones, threads, thread history, links, insights, install settings | `nomisod admin import -in FILE.json [-db TARGET]`, into a new or empty database only |
| `personal` | a signed-in person, from My page: `/me/export.json` (and `/me/export.md` to read) | that person's own entries, **drafts included**, with their captures and threads | not importable |

A team export is portable data. It is not a complete copy of the server. For a complete copy (sign-in state, digests, audit log, usage and job queue), use a backup: [backup-restore.md](backup-restore.md).

Both files hold personal data: names, email addresses and research text. Store and send them like the database itself. `nomisod admin export` creates its file with mode 0600 and never overwrites one. The personal export is a browser download, saved wherever the browser saves it.

The export code is in `internal/store/export.go`. `TestExportCoversEveryColumn` (`internal/admin/export_test.go`) fails when someone adds a table or column that is neither exported nor listed below under [Left out](#left-out). So the format and this page change together.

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
- `version` is the format version, 1 here. A change an older importer would misread raises it. Import refuses a version it does not know. It also refuses a field it does not know, rather than drop it.
- `schema_version` is the database migration the data came from. It is for information only: import writes into the importing binary's schema.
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
| `is_admin` | `true` for an admin (schema 13 on); missing in an older export, read as `false` |
| `invite_expires` | time while an invitation is unused, else `null`. Kept so an expired invitation still cannot sign in after an import; missing in an older export, read as `null` |

No credential of any kind: see [Left out](#left-out).

### `captures`

One per sync, paste or hook chunk that has at least one exported entry.

| Field | |
|---|---|
| `id` | kept on import |
| `author` | person name |
| `source` | `claude-chat`, `chatgpt`, `claude-code`, `codex`, `web-paste` or `cli` |
| `source_ref` | chat title, or repository and session; `null` once no live entry of the capture is left, and `null` for a capture the team never saw (its only exported entries are drafts its author deleted) |
| `consent` | `explicit`, `standing` or `none` |
| `conversation_key` | the assistant's opaque id for the chat, or `null`; with `author` it tells which earlier entries a later sync from that chat is checked against |
| `created` | time |

### `entries`

Shared entries, and every withdrawn entry as a tombstone. A tombstone is the entry's record with its text removed. Withdrawn entries include a draft its author deleted, so that its withdrawal guard moves with it. Live drafts are not exported.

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
| `created`, `shared_at`, `placed_at` | times; `placed_at` is when job place decided where the entry belongs, `null` if not yet; `shared_at` is `null` for a draft its author deleted |
| `dedupe_salt`, `dedupe_hash`, `dedupe_hash_corrected` | the withdrawal guard, base64, or `null` for an entry saved without a conversation key: see below |

A withdrawn entry is a tombstone. Its id, author, kind, evidence, times and thread stay, so citations of it still resolve to "withdrawn". Its text is gone, in the database and in the file.

#### The withdrawal guard

When an assistant saves an entry with a conversation key (`sync_research`), the server stores two values:

- `dedupe_salt`: a 16-byte random salt;
- `dedupe_hash`: SHA-256 of that salt followed by the entry's dedupe key, its kind and normalised title (`internal/entrycheck.DedupeKey`).

After a correction that changes the kind or title, `dedupe_hash_corrected` holds the same for the new wording.

Withdrawal blanks the text but keeps these. So when the assistant sends its cumulative findings from the same chat again, a withdrawn entry matches its hash and is never saved again ("withdrawn stays withdrawn"; migrations 0006 and 0009).

They are exported. Import writes them back unchanged with the captures' `author` and `conversation_key`, so the guard works the same after an import. `TestWithdrawnStaysWithdrawnAfterImport` (`internal/admin/export_test.go`) sends the same chat's entries again to the original and to the imported database, and gets the same answer from both. Without them, a sync from an old chat would save a withdrawn entry again, and a draft its author deleted could come back, shared.

They are not credentials and sign nobody in. They reveal nothing that is not already in the export:

- For a live entry, the kind and title are in the file in plain text.
- For a withdrawn one, the salt is random and unique to the row. So the hash can only confirm a guess of the exact kind and title, one row at a time. Anyone holding the database (or a backup) can do that too.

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

Fields are those of the team export. `status` can also be `draft`. The withdrawal guard fields are always `null`: a personal export is not imported. The Markdown download (`/me/export.md`) lists the same entries by status for reading.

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
| `entry_embeddings` | vectors derived from shared entries by one embedding model. With `NOMISO_RETRIEVAL=hybrid`, job embed rebuilds them after an import for every shared entry that has none (docs/retrieval-benchmark.md) |
| `captures.idempotency_key` | the retry key of a request; for an assistant's sync it is an unsalted hash of the whole request's text, and the withdrawal guard does not need it. Import gives each capture `import:<id>`, which no client sends, so a request from before the export sent again is not answered from its earlier result; with a conversation key, the guard still deduplicates its entries |
| `captures.raw_text` | a pasted chat, deleted after extraction or within 24 hours |
| `captures.result` | ids a repeated request answers with; tied to the idempotency key |
| `people.invited_by` | which admin sent the latest invitation; a record of who did what, like `audit`, kept by a backup |
| `threads.refresh_seen` | digests of the entries the last refresh read; job refresh rebuilds it at its next run of the thread |
| live drafts, and links and insights that touch a draft | a draft is only its author's (open-source PRD section 3: drafts never reach other people's search, AI jobs or export). The author's personal export holds them. A live draft is not guarded like a withdrawn entry: after an import, a sync from its chat can save it again |
