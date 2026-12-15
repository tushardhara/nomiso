# M0: baseline and audit for the open-source direction

Written 15 Dec 2026 against `main` at `9ad34b9` (the baseline named in [`docs/PRD-oss.md`](../PRD-oss.md) section 2). This is milestone M0 of that PRD: freeze what exists, record how it behaves, and list what has to change. Nothing here is a model-quality claim.

## Tests

`env -u DEVELOPER_DIR make check` (go vet, go test, go build) **passes** on `9ad34b9`: every package `ok`, both binaries build.

## Frozen scores (offline, no model, no network)

| What | Result | Source |
|---|---|---|
| Retrieval benchmark, 25 paraphrase questions, PASS@5 (right entry or its thread in the top 5) | **19/25 (76%)**, target 80%: fails | `go test ./internal/bench -run TestRetrievalBenchmark -v`, [`docs/M2-benchmark.md`](../M2-benchmark.md) |
| Same, ENTRY@5 (the right entry itself in the top 5) | 6/25 (24%) | same |
| Retrieval, 11 keyword questions, PASS@5 | 11/11 (100%) | same |
| Same paraphrase questions without common words | 11/25 (44%), ENTRY@5 0/25 | same |
| Placement check on the seeded dataset | 54/58 (93.1%) | `go test ./internal/jobs -run TestPlaceSeededDataset -v` |
| M3 synthesis checks | 13 checks pass offline | [`docs/M3-eval.md`](../M3-eval.md) |

The placement and synthesis numbers replay **recordings written by hand** (oracle answers), so they test the pipeline, not a model. The live model run in `docs/M3-eval.md` has not been performed. Thread credit carries most of the paraphrase PASS@5; entry-level retrieval is weak (24%). These are the numbers M5 must beat or report against.

## How the server uses a model today

| Job | Model kind | When | Without a model |
|---|---|---|---|
| Paste extraction (web) | `extract` | on paste | paste box says extraction is unavailable; nothing stored |
| Placement | `place` | one call per newly shared entry; up to 50 open threads + keyword matches offered | entry stays searchable, unplaced, with the provisional keyword suggestion |
| Thread refresh | `refresh` | nightly 00:30 (team zone) per stale thread, or on demand | thread shows entries, no new understanding |
| Review (contradictions, duplicates, supersession) | `review` | nightly 02:00 | no insights |
| Daily digest email | `digest` | 20:00 daily | template digest emailed, labelled |
| Meeting brief email | `digest` | 30 min before each `NOMISO_MEETINGS` meeting | template brief emailed |

MCP reads (`search_brain`, `get_team_context`, `get_thread`, `prepare_meeting`) and `sync_research` make **no** model call. One provider exists (Anthropic, `ANTHROPIC_API_KEY`); a replay fake is used in development. Every call goes through daily token caps (default 300,000 tokens/day, never unlimited) and is recorded in `llm_usage`. The CLI's client-side summarizer is a separate command (Claude Code by default) that runs on the user's machine.

Live installation data was **not** inspected: the server was not touched for this audit.

## Security and privacy audit

Scans run on the whole history (222 commits, all refs). Findings are summarised here without values.

- **gitleaks** (`gitleaks git --redact`): 11 findings, **all in test files** and all deliberate fake credentials that exercise the redaction and secret-refusal code: `internal/redact/redact_test.go` (3), `internal/redact/keyblock_test.go` (2), `internal/cli/flush_test.go` (3), `internal/api/captures_test.go`, `internal/eval/score_test.go`, `m0/stub/mcp_test.go` (1 each).
- **trufflehog** (`--only-verified`): 0 verified secrets.
- **Private infrastructure:** every host value kept outside the repo by the owner (server, origin, host names, proxy paths, bucket and endpoint, sending address) was searched for in the tree and in every commit's patch. The only matches are generic words (a file name, a temp-dir prefix, the word "playable" in a test that checks the fictional dataset uses no real names). No host name, IP address, account id, operational path or real email address is in the tree or history.
- **Emails:** only `example.com`/`example.test` style addresses, test fixtures and Resend's public test sender.
- **Internal data:** the founders' first names appear in the M0-era documents (now in `docs/archive/`, plus `docs/prompts/M0-no-typing.md`, which a migration cites, `docs/HOSTING.md` and `deploy/vps/`) and in the throwaway `m0/` stub. They are not secrets. The docs PR archived the M0 material and took the names out of `docs/DEPLOY.md`; the guides do not name people.
- **History rewriting:** not needed on this evidence. Any rewrite remains an owner decision.
- `bin/` holds local build outputs and videos but is git-ignored; nothing there is tracked.

## License and assets

- No `LICENSE` at the baseline. The owner chose Apache-2.0 subject to a rights review: see the license PR (`docs/oss/rights-review.md`), whose merge is the owner's confirmation.
- `site/assets/scientist.webp` depicts a recognizable One Piece character, and the site and README credit the franchise. `island.webp` and `records.webp` are AI-generated stills of the same fan setting; `crew.webp` and `sky.webp` are AI-generated stills. The site PR removes the character art and franchise references; the other stills need an owner decision.
- Bundled third-party files: three.js (MIT) and the Outfit font (OFL) under `site/assets/`, with their licenses.

## Drift from the open-source PRD

| PRD expects | Baseline has |
|---|---|
| Neutral texts naming the configured organization; Playable as an opt-in profile | "Playable" and "founders" hard-coded in MCP instructions and tool descriptions, pages and the extraction prompt |
| Configurable IANA time zone | `Asia/Kolkata` hard-coded (`jobs.TeamZone`), "India time" in texts |
| Typed, validated, versioned configuration | Environment read in several packages |
| No digest or pre-meeting emails | Daily digest at 20:00 and meeting briefs emailed; correction-notice emails |
| SMTP, Resend, dev and disabled mail by name | Resend or a dev directory, chosen implicitly |
| Root `compose.yaml`, non-root image starting `nomisod` | Only the shared-host kit under `deploy/nomisod`, Litestream as mandatory entrypoint, external network |
| Admin bootstrap, invitations, disable from the web | `nomisod admin person add/disable/enable` on the server shell only |
| Export/import and documented backup/restore without R2 | Litestream to R2 only |
| CLI on macOS and Linux | macOS only (keychain, launchd) |
| Anthropic, OpenAI, Gemini, Ollama, per-job provider | Anthropic only |
| FTS + embeddings hybrid, public benchmark | FTS5 only; benchmark fails its own 80% rule |
| LICENSE, CONTRIBUTING, SECURITY, templates, release CI | none; CI runs vet/test/build only |

The PR plan that closes these is [`plan.md`](plan.md).
