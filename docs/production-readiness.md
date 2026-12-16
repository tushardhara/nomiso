# Production readiness

The follow-up to the open-source build ([`docs/PRD-oss.md`](PRD-oss.md), PRs #38–#54). It tracks the readiness roadmap synced to Nōmiso as entries #361–#370 ("Nōmiso readiness PRD 1/10" to "10/10", 16 Dec 2026), section by section, against the code on `main`. It is kept up to date by the readiness PRs.

**Status words.** *Done*: built and checked, with the evidence named. *Partial*: some of it is built, or it is built but not checked where it matters (a live model, a clean machine, the live install). *Missing*: not built. *Blocked*: waits for an owner decision, an approved spend or a person's step. Merged code is not "validated" until a check names its evidence.

**Baseline.** `main` at 749c50e (16 Dec 2026): the 16 open-source PRs #38–#53 and the redesign #54. `make check`, compose smoke and CI pass. No release is tagged (`git tag -l` is empty).

**Sources.** The bodies of #361–#370 were read whole. Their details come back from `search_brain` cut at 500 characters (`internal/mcpserver/tools.go`, `searchDetail`), so for 8 of the 10 only the start of the detail was read (#372 asks the owner for the full text). Entry #314 (original PRD 6/9) was not returned by any search; `docs/PRD-oss.md` section 6 has its content.

## Release verdict

**Not ready for a public v0.x release, and not ready for a public free cloud.** Blocking: placement is not filing new entries on the live install (Nōmiso #371), job place's quality has never been measured on a live model that read the whole prompt, restore can bring back withdrawn research (section 6), two site images await a rights decision, and private vulnerability reporting is off.

## Phase A: intelligence reliability and cost (readiness 2–4)

| Requirement | Status | Evidence |
|---|---|---|
| #341 incident: rejected new-thread answers retried at full price | Partial | PR #55: a rejected answer is paid for at most twice, not up to six times per nomisod start, and a restart does not pay for it again. Whether retries or the volume of entries spent the 991k tokens is not known: live logs and `nomisod admin usage` are the owner's to read. |
| Entries still unplaced on live (#341–#370 have no thread) | Blocked | Seen through `search_brain` on 16 Dec (Nōmiso #371). The cause needs the live logs. |
| Queue and cost observability (queue depth and age, tokens per job and per entry, retries, failures) | Partial | PR #59: `nomisod admin jobs` shows the queue by kind, the oldest due job's age, retries, failures grouped by reason, entries waiting for a thread, and place tokens per entry placed. Not yet on a web page. |
| Compact placement input | Partial | PR #57: `nomisod admin benchmark -placement` measures what job place sends on six fictional teams merged into one (36 threads): about 21 KB, about 5,700 tokens, mostly the thread list. Fewer threads loses the right one (79% offered); 120-character understandings cut input by 30% and keep every thread. The default is unchanged until a paid live run. See [`intelligence-benchmark.md`](intelligence-benchmark.md). |
| Ollama prompts cut to 2048 tokens | Fixed in PR #58 | Found by the placement benchmark: without `num_ctx`, Ollama 0.5.11 read 2048 tokens of a ~24 KB place prompt on every call (0/42 right). The fix sizes `num_ctx` per call and rejects an answer whose prompt was evidently cut. |
| Provider and model per job (today one provider per server) | Missing | `internal/llm/config.go`: `NOMISO_LLM_PROVIDER` applies to every job kind. |
| Incremental, debounced refresh | Partial | A thread under 60 shared entries is sent whole on every refresh (`internal/jobs/refresh.go`, `RefreshFullLimit`); the nightly run refreshes only stale threads. |
| Model-free high-confidence placement | Missing, by decision | The best rule reached 88% precision on held-out data, below the 90% gate (`docs/retrieval-benchmark.md`). Not built. |
| Live evaluation across providers (readiness 4) | Blocked | Needs an approved paid budget for Anthropic, OpenAI and Gemini. Local Ollama runs are free and are reported separately. |
| Embedding tokens counted against caps and in usage | Missing | `internal/jobs/embed.go` does not record embedding usage. |

## Phase B: lifecycle, security, privacy, release (readiness 5–7)

| Requirement | Status | Evidence |
|---|---|---|
| Withdrawal reaches every derived store | Done | One transaction in `internal/store/withdraw.go`: text, FTS (secure-delete), embeddings, links, insights, understandings and their revisions, place-job hints, capture raw text. Tested in `internal/jobs/withdraw_test.go` (scans every column of every table). |
| Restore cannot bring back withdrawn research or revoked access | Missing | `docs/backup-restore.md` asks the operator to redo withdrawals and disables by hand. No journal outside the database. |
| Restore fails closed | Partial | `nomisod admin restore` writes a marker and nomisod refuses to start while it exists. The Litestream image restores with `-restore-if-db-not-exists`, so a wrong bucket starts a blank database; the quickstart rollback copies files without the checked restore. |
| Release artifacts (images, binaries, SBOM, checksums) | Partial | `.github/workflows/release.yml` is defined and has never run (a tag is a public release: owner). PR #56 puts `LICENSE`, `NOTICE` and the linked Go modules' licence texts in every archive and the image. |
| Licence and rights | Blocked | Apache-2.0 `LICENSE` and `NOTICE` are merged. The owner still has to confirm rights (`docs/oss/rights-review.md`) and decide on `site/assets/island.webp` and `records.webp` (described there as One Piece-derived). |
| Private vulnerability reporting | Blocked | Off (`gh api .../private-vulnerability-reporting` returns `enabled: false`), so `SECURITY.md`'s channel does not work. Owner switch (Nōmiso #358). |
| Sign-in abuse limits | Partial | 5 codes an hour per address, 500 an hour server-wide, 10 wrong codes a day per address; no per-IP limit, so a third party can lock an address out for a day. |
| First-run wizard, AI connectivity test, status page | Missing | First admin by `nomisod admin bootstrap` only; `/healthz` reports status and version only. |
| Clean-machine install by an unrelated team, live connectors | Blocked | Needs a person on a clean machine and real ChatGPT/Claude accounts. |

## Phase C: free cloud (readiness 8–9)

| Requirement | Status | Evidence |
|---|---|---|
| Isolated workspace per team | Done (operator kit) | `deploy/cloud/workspace.compose.yaml`: own container, volume, network, read-only root, 0.5 CPU, 256 MiB. Isolation tests in `internal/server/isolation_test.go`. |
| Self-service signup, abuse prevention, idle suspension, storage limit, BYOK | Missing | `docs/cloud.md` lists them as not built. |
| Monthly and fleet-wide spend caps | Missing | Caps are daily tokens per workspace (`internal/llm/caps.go`); they do not depend on the model's price. |
| Cloud backups, monitoring, budget alarm | Missing | `docs/cloud.md`. |
| Cost benchmark (10/100/500/1,000 workspaces) | Missing | No measurement of CPU, memory or disk per workspace. |
| Operator policy (region, retention, subprocessors, contact) | Blocked | `docs/cloud.md` policy section is `TODO(owner)`. |

## Phase D: UI (readiness 9)

| Requirement | Status | Evidence |
|---|---|---|
| Stylesheet not stale behind Cloudflare | Missing | `/assets/app.css` has no version in its URL (Nōmiso #355, #356). |
| Strict CSP | Done | `default-src 'none'`; no script on app pages. Cloudflare's injected beacon is blocked, by design (#351). |
| Skip link, live region for status notes | Missing | Present on the site, not on the app pages. |
| Pending, unplaced and failed work visible; model and cost status | Missing | Only a "needs refresh" tag on threads. The threads page and the MCP capture reply say entries are filed "within a minute", which is not true under a cap. |
| Signed-in pages checked on live after #54 | Blocked | Nōmiso #360: needs someone signed in on the live install. |

## Owner decisions and steps

1. Read-only numbers from the live install: `nomisod admin usage --days 7`, place jobs by state and `last_error`, the provider and model per job kind. They settle #341 and #371.
2. A paid budget for the live evaluation (readiness 4). None is spent without it.
3. Rights confirmation, the decision on the two site images, and turning on private vulnerability reporting.
4. The full text of the readiness PRD details (Nōmiso #372).
5. Whether a larger local model may be downloaded for free local live checks (the machine has only `qwen2.5-coder:1.5b`, too small to judge placement quality).

## Pull requests

| PR | Phase | What | Merge after |
|---|---|---|---|
| #55 | A | A rejected placement answer is paid for at most twice, not up to six times per start | — |
| #58 | A | Ollama `num_ctx` sized per call; prompts were cut to 2,048 tokens | — |
| #57 | A | `nomisod admin benchmark -placement`, `docs/intelligence-benchmark.md` (contains #55 and #58's commit) | #55, #58 |
| #59 | A | `nomisod admin jobs`: queue, failures, placement backlog, tokens per placed entry | — |
| #56 | B | `LICENSE`, `NOTICE`, third-party licences in release archives and the image | — |
