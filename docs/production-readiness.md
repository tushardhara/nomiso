# Production readiness

The follow-up to the open-source build ([`docs/PRD-oss.md`](PRD-oss.md), PRs #38–#54). It tracks the readiness roadmap synced to Nōmiso as entries #361–#370 ("Nōmiso readiness PRD 1/10" to "10/10", 16 Dec 2026), section by section, against the code on `main`. It is kept up to date by the readiness PRs.

**Status words.** *Done*: built and checked, with the evidence named. *Partial*: some of it is built, or it is built but not checked where it matters (a live model, a clean machine, the live install). *Missing*: not built. *Blocked*: waits for an owner decision, an approved spend or a person's step. Merged code is not "validated" until a check names its evidence.

**Baseline.** `main` at 749c50e (16 Dec 2026): the 16 open-source PRs #38–#53 and the redesign #54. `make check`, compose smoke and CI pass. No release is tagged (`git tag -l` is empty).

**Sources.** The bodies of #361–#370 were read whole. Their details come back from `search_brain` cut at 500 characters (`internal/mcpserver/tools.go`, `searchDetail`), so for 8 of the 10 only the start of the detail was read (#372 asks the owner for the full text). Entry #314 (original PRD 6/9) was not returned by any search; `docs/PRD-oss.md` section 6 has its content.

## Release verdict

**Not ready for a public v0.x release, and not ready for a public free cloud.** Blocking: on the live install the daily token cap ran out on 14, 15 and 16 Dec 2026, so new entries wait for a thread (46 waiting at deploy), and 9 refresh jobs failed on rejected output (PR #70 moves citations written into a sentence or heading out of the text); job place's quality has never been measured on a live model that read the whole prompt; two site images await a rights decision; and private vulnerability reporting is off. PRs #55–#59 and #61–#69 were merged and deployed to the live install on 16 Dec 2026 (version 91684a9). Deployed is not validated: only start-up, health, sign-in, the MCP endpoint's refusal without a token and the stylesheet were checked there.

## Phase A: intelligence reliability and cost (readiness 2–4)

| Requirement | Status | Evidence |
|---|---|---|
| #341 incident: rejected new-thread answers retried at full price | Partial | PR #55: a rejected answer is paid for at most twice, not up to six times per nomisod start, and a restart does not pay for it again. Over the 7 days to 16 Dec the live install's 341 place calls placed 338 entries, so at most 3 calls in the week were paid retries: the volume of entries spent the cap, not retries ([`cost-benchmark.md`](cost-benchmark.md)). |
| Entries still unplaced on live (#341–#370 have no thread) | Blocked | Seen through `search_brain` on 16 Dec (Nōmiso #371). The cause needs the live logs. |
| Queue and cost observability (queue depth and age, tokens per job and per entry, retries, failures) | Partial | PR #59: `nomisod admin jobs` shows the queue by kind, the oldest due job's age, retries, failures grouped by reason, entries waiting for a thread, and place tokens per entry placed. Not yet on a web page. |
| Compact placement input | Partial | PR #57: `nomisod admin benchmark -placement` measures what job place sends on six fictional teams merged into one (36 threads): about 21 KB, about 5,700 tokens, mostly the thread list. Fewer threads loses the right one (79% offered); 120-character understandings cut input by 30% and keep every thread. The default is unchanged until a paid live run. See [`intelligence-benchmark.md`](intelligence-benchmark.md). |
| Ollama prompts cut to 2048 tokens | Fixed in PR #58 | Found by the placement benchmark: without `num_ctx`, Ollama 0.5.11 read 2048 tokens of a ~24 KB place prompt on every call (0/42 right). The fix sizes `num_ctx` per call and rejects an answer whose prompt was evidently cut. |
| Provider and model per job (today one provider per server) | Missing, proposal | `internal/llm/config.go`: `NOMISO_LLM_PROVIDER` applies to every job kind. Proposal for the owner: `NOMISO_LLM_PROVIDER_<KIND>` naming one of the configured providers, each with its own key and endpoint checks. Not built, because the readiness PRD detail that fixes the config shape is cut off (#372). |
| Incremental, debounced refresh | Partial | A thread under 60 shared entries is sent whole on every refresh (`internal/jobs/refresh.go`, `RefreshFullLimit`); the nightly run refreshes only stale threads. |
| Model-free high-confidence placement | Missing, by decision | The best rule reached 88% precision on held-out data, below the 90% gate (`docs/retrieval-benchmark.md`). Not built. |
| Live evaluation across providers (readiness 4) | Blocked | Needs an approved paid budget for Anthropic, OpenAI and Gemini. Local Ollama runs are free and are reported separately. |
| Embedding tokens counted against caps and in usage | Partial (PR #62) | Every embedding call is recorded in `llm_usage` as kind `embed` and capped by `NOMISO_EMBED_DAILY_TOKENS` (default 2,000,000). The generative caps leave them out. Not run against a live embedding provider. |

## Phase B: lifecycle, security, privacy, release (readiness 5–7)

| Requirement | Status | Evidence |
|---|---|---|
| Withdrawal reaches every derived store | Done | One transaction in `internal/store/withdraw.go`: text, FTS (secure-delete), embeddings, links, insights, understandings and their revisions, place-job hints, capture raw text. Tested in `internal/jobs/withdraw_test.go` (scans every column of every table). |
| Restore cannot bring back withdrawn research or revoked access | Done in PR #63 | `restore -force` reads the replaced database's withdrawals, disabled people and live sign-ins first, and applies them to the restored copy before the marker is removed. An unreadable database refuses the restore unless `-no-reconcile`. The carry-over runs on the copy before the swap, so a failure leaves the replaced database in place. An empty replaced database is not used as a source. Clean-instance restores still need withdrawals repeated by hand, and the restore says so. |
| Restore fails closed | Partial (PRs #63, #64) | The marker as before; with `NOMISO_REQUIRE_DB=1` (PR #64), `nomisod` and `nomisod admin` refuse a missing database, so Litestream's "no backup found, starting fresh" on a wrong bucket stops the service instead of serving an empty database. Run locally under Litestream 0.5.20 with an empty file replica: `nomisod` refused and Litestream exited 1. Not run against R2. |
| CI supply chain | Partial | PR #66 pins `pages.yml`'s actions by commit, as `ci.yml` and `release.yml` already were. `govulncheck` and `actionlint` are not in CI (owner decision: both download and run a tool). |
| Quickstart rollback | Missing | `docs/quickstart.md` rolls back by deleting the database and writing the old copy over it, with no checks and nothing kept aside. A checked restore would migrate the copy to the new schema, so the rollback must use the old version's restore. Not changed: needs a compose test. |
| Release artifacts (images, binaries, SBOM, checksums) | Partial | `.github/workflows/release.yml` is defined and has never run (a tag is a public release: owner). PR #56 puts `LICENSE`, `NOTICE` and the linked Go modules' licence texts in every archive and the image. |
| Licence and rights | Blocked | Apache-2.0 `LICENSE` and `NOTICE` are merged. The owner still has to confirm rights (`docs/oss/rights-review.md`) and decide on `site/assets/island.webp` and `records.webp` (described there as One Piece-derived). |
| Private vulnerability reporting | Blocked | Off (`gh api .../private-vulnerability-reporting` returns `enabled: false`), so `SECURITY.md`'s channel does not work. Owner switch (Nōmiso #358). |
| Sign-in abuse limits | Done in PR #65 | Added 30 sign-in form posts an hour per client IP, so one client cannot use up the 500-an-hour server-wide limit. Remaining: `HeaderClientIP` trusts the forwarded header from any private peer, not only the proxy. |
| First-run wizard, AI connectivity test, status page | Missing | First admin by `nomisod admin bootstrap` only; `/healthz` reports status and version only. |
| Clean-machine install by an unrelated team, live connectors | Blocked | Needs a person on a clean machine and real ChatGPT/Claude accounts. |

## Phase C: free cloud (readiness 8–9)

| Requirement | Status | Evidence |
|---|---|---|
| Isolated workspace per team | Done (operator kit) | `deploy/cloud/workspace.compose.yaml`: own container, volume, network, read-only root, 0.5 CPU, 256 MiB. Isolation tests in `internal/server/isolation_test.go`. |
| Self-service signup, abuse prevention, idle suspension, storage limit, BYOK | Missing | `docs/cloud.md` lists them as not built. |
| Monthly and fleet-wide spend caps | Partial | PR #67: `NOMISO_LLM_MONTHLY_TOKENS`, 2,000,000 per cloud workspace. No fleet-wide total or budget alarm. |
| Cloud backups, monitoring, budget alarm | Missing | `docs/cloud.md`. |
| Cost benchmark (10/100/500/1,000 workspaces) | Partial | [`cost-benchmark.md`](cost-benchmark.md): measured tokens per place call, estimated cost per 1,000 entries, cap arithmetic. No per-workspace CPU, memory or disk measurement. [`cloud-readiness.md`](cloud-readiness.md) has the cloud gap list. |
| Operator policy (region, retention, subprocessors, contact) | Blocked | `docs/cloud.md` policy section is `TODO(owner)`. |

## Phase D: UI (readiness 9)

| Requirement | Status | Evidence |
|---|---|---|
| Stylesheet not stale behind Cloudflare | Partial (PR #68) | Pages link `/assets/app.css?v=<content hash>`, so a new stylesheet is a new URL whatever Cloudflare does with `no-cache` (Nōmiso #350, #355, #356 option 2). Not checked through Cloudflare. |
| Strict CSP | Done | `default-src 'none'`; no script on app pages. Cloudflare's injected beacon is blocked, by design (#351). |
| Skip link, live region for status notes | Done in PR #69 | A skip link on every app page (the Playable goldens change by that line and `id="main"`). No `aria-live` region, by design: the pages run no script, so each status is a page load. PR #61's notes carry `role="status"`. |
| Pending, unplaced and failed work visible; model and cost status | Partial | PR #61: the capture reply and the threads page say when filing is behind (queued more than 10 minutes), and the threads page says how many entries no job will file. No model or cost status page. |
| Signed-in pages checked on live after #54 | Blocked | Nōmiso #360: needs someone signed in on the live install. |

## Owner decisions and steps

1. Done 16 Dec 2026, on a copy of the live database at deploy ([`cost-benchmark.md`](cost-benchmark.md)): the 1,000,000-token daily cap was 93–99% used on 14, 15 and 16 Dec, and 46 placements were postponed by it. On 16 Dec the whole day's budget went between 00:00 and about 00:25 IST, to a backlog postponed by the earlier days' caps: 120 place calls, 118 of which placed an entry. So the entries in #341 and #371 were held back by the backlog under the cap, not lost and not paid for twice. Check that the backlog drains after the next reset before deciding whether to raise the cap or cut the place prompt (the 120-character understanding saves about 30% on fictional data).
2. A paid budget for the live evaluation (readiness 4). None is spent without it.
3. Rights confirmation, the decision on the two site images, and turning on private vulnerability reporting.
4. The full text of the readiness PRD details (Nōmiso #372), and the shape of per-job provider settings.
5. Whether a larger local model may be downloaded for free local live checks (the machine has only `qwen2.5-coder:1.5b`, too small to judge placement quality).
6. Whether to add `govulncheck` and `actionlint` to CI.
7. Done 16 Dec 2026: `NOMISO_REQUIRE_DB=1` is set in the live install's `config.env`, and the retired `NOMISO_LLM_MODEL_DIGEST` is removed.
8. Whether `.tastemaker/` (design-tool notes, no secrets) stays tracked in the public repository.
9. A cloud budget and the data and provider policy (`docs/cloud.md`) before any cloud launch.

## Pull requests

#55–#59 and #61–#69 were merged on 16 Dec 2026 and deployed as version 91684a9; this document (#60) was merged last. "Done" above means built and tested in its pull request, not checked in live use.

| PR | Phase | What | Merge after |
|---|---|---|---|
| #55 | A | A rejected placement answer is paid for at most twice, not up to six times per start | — |
| #58 | A | Ollama `num_ctx` sized per call; prompts were cut to 2,048 tokens | — |
| #57 | A | `nomisod admin benchmark -placement`, `docs/intelligence-benchmark.md` (contains #55 and #58's commit) | #55, #58 |
| #59 | A | `nomisod admin jobs`: queue, failures, placement backlog, tokens per placed entry | — |
| #61 | A | "Filing is behind" instead of "within a minute" when it is not true | #59 |
| #62 | A | Embedding calls recorded and capped (`NOMISO_EMBED_DAILY_TOKENS`) | — |
| #56 | B | `LICENSE`, `NOTICE`, third-party licences in release archives and the image | — |
| #63 | B | Restore carries withdrawals, disables and revocations over; fails closed | — |
| #64 | B | `NOMISO_REQUIRE_DB`: refuse to start on a missing database | — |
| #65 | B | 30 sign-in form posts an hour per client IP | — |
| #66 | B | `pages.yml` actions pinned by commit | — |
| #67 | C | Monthly token cap, and per cloud workspace | #62 |
| #68 | D | Stylesheet URL versioned by content | — |
| #69 | D | Skip link on the app pages | #68 |
| #70 | A | Refresh moves citations out of its text instead of rejecting the answer; at most two paid answers per job, so a failing thread costs at most two calls a night | — (open) |
| #60 | — | This document, `cost-benchmark.md`, `cloud-readiness.md` | last |

All of #55–#69 merged together into one branch pass `make check` (checked 16 Dec).
