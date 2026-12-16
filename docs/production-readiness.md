# Project status

Last checked: 16 Dec 2026, against the code on `main`.

## Summary

Nōmiso is not ready for a public release yet, and the hosted cloud is not ready for anyone outside the team. The founding team uses it on their own server.

What blocks a public release:

- No release is tagged and no image is published. Installs build from source.
- The quality of job `place` (filing entries into threads) has never been measured on a live model that read the whole prompt. A paid evaluation needs the owner's budget.
- The founding team's install ran out of its daily token cap (1,000,000 tokens) on 14, 15 and 16 Dec 2026. New entries then waited for a thread. Details: [cost-benchmark.md](cost-benchmark.md).
- The rights review is not confirmed by the owner (see below).
- Private vulnerability reporting is off on GitHub, so the channel in [SECURITY.md](../SECURITY.md) does not work yet.

Status words used below:

- Done: built and tested, with the evidence named.
- Partial: some of it is built, or it is built but not checked where it matters (a live model, a clean machine, the live install).
- Missing: not built.
- Blocked: waits for an owner decision, an approved spend or a person's step.

## AI jobs: reliability and cost

| Item | Status | Notes |
|---|---|---|
| Rejected placement answers paid for again | Partial | A rejected answer is now paid for at most twice, and a restart does not pay again. Over 7 days the live install made 341 place calls and placed 338 entries, so the volume of entries spent the cap, not retries. |
| Rejected thread summaries | Partial | Citations written into a sentence or heading are now moved out instead of rejecting the answer. At most two paid answers per job. Not yet checked on the live install. |
| Entries left without a thread on the live install | Blocked | Finding the cause needs the live logs. |
| Queue and cost visibility | Partial | `nomisod admin jobs` shows the queue, failures, entries waiting for a thread and tokens per placed entry. Not on a web page yet. |
| Smaller placement prompt | Partial | Measured on fictional data ([intelligence-benchmark.md](intelligence-benchmark.md)). Shorter thread summaries cut input by about 30%. The default stays until a paid live run. |
| Ollama prompts cut to 2,048 tokens | Done | The context size is now set per call, and an answer to a cut prompt is rejected. |
| A different provider or model per job | Missing | Today one provider serves every job (`NOMISO_LLM_PROVIDER`). A proposal waits for the owner. |
| Incremental thread refresh | Partial | A thread under 60 entries is sent whole on every refresh. The nightly run refreshes only changed threads. |
| Placement without a model | Missing, by decision | The best rule reached 88% precision on held-out data, below the 90% gate ([retrieval-benchmark.md](retrieval-benchmark.md)). |
| Live evaluation across providers | Blocked | Needs an approved budget for Anthropic, OpenAI and Gemini. |
| Embedding tokens counted and capped | Partial | Recorded in usage and capped by `NOMISO_EMBED_DAILY_TOKENS`. Not run against a live embedding provider. |

## Data safety, security and release

| Item | Status | Notes |
|---|---|---|
| Withdrawal reaches every derived store | Done | One transaction in `internal/store/withdraw.go`. A test scans every column of every table. |
| A restore cannot bring back withdrawn research or revoked access | Done | `restore -force` carries withdrawals, disabled people and sign-ins over to the restored copy. A restore into a clean instance needs withdrawals repeated by hand, and says so. |
| Refuse to start on a missing database | Partial | `NOMISO_REQUIRE_DB=1`. Tested locally with Litestream 0.5.20. Not run against R2. |
| CI supply chain | Partial | GitHub Actions are pinned by commit. `govulncheck` and `actionlint` are not in CI (owner decision). |
| Rollback in the upgrade guide | Missing | [upgrade.md](upgrade.md) rolls back by writing the old copy over the database, with no checks. It carries a warning. |
| Release artifacts | Partial | `.github/workflows/release.yml` is defined but has never run. Archives and the image include the licence texts. |
| Licence and rights | Blocked | `LICENSE` and `NOTICE` are in place. The owner must confirm the [rights review](oss/rights-review.md). It still describes `site/assets/island.webp` and `records.webp` as fan art, but both were redrawn from the site's own code on 15 Dec 2026 (`scripts/stills.cjs`). The owner should confirm and update the review. |
| Private vulnerability reporting | Blocked | Off (`enabled: false`, checked 16 Dec 2026). The owner must turn it on. |
| Sign-in abuse limits | Done | 30 sign-in form posts an hour per client IP. Remaining gap: the forwarded client IP header is trusted from any private address, not only the proxy. |
| First-run wizard, AI connection test, status page | Missing | The first admin is added with `nomisod admin bootstrap`. `/healthz` reports status and version only. |
| Install by an unrelated team on a clean machine, with live connectors | Blocked | Needs a person, a clean machine and real Claude and ChatGPT accounts. |

## Hosted cloud

| Item | Status | Notes |
|---|---|---|
| Isolated workspace per team | Done | Operator kit in `deploy/cloud`. Isolation tests in `internal/server/isolation_test.go`. |
| Self-service sign-up, abuse checks, idle suspension, storage limits, bring-your-own key | Missing | Listed in [cloud.md](cloud.md). |
| Monthly and fleet-wide spend caps | Partial | `NOMISO_LLM_MONTHLY_TOKENS`, 2,000,000 per workspace. No fleet-wide total or budget alarm. |
| Cloud backups, monitoring, budget alarm | Missing | See [cloud.md](cloud.md). |
| Cost per workspace | Partial | Token figures and estimates in [cost-benchmark.md](cost-benchmark.md). No CPU, memory or disk measurement. |
| Operator policy (region, retention, sub-processors, contact) | Blocked | `TODO(owner)` in [cloud.md](cloud.md). |

## Web pages

| Item | Status | Notes |
|---|---|---|
| Stylesheet not stale behind a cache | Partial | The stylesheet URL changes with its content. Not checked through Cloudflare. |
| Strict content security policy | Done | No script on app pages. |
| Skip link | Done | On every app page. |
| Pending and failed work visible | Partial | The pages say when filing is behind. No model or cost status page. |
| Signed-in pages checked on the live install after the redesign | Blocked | Needs someone signed in on the live install. |
| Withdraw note on My page | Known issue | It still mentions emailed digests and a one-line correction notice. Both were retired. Changing the text changes the pinned Playable texts, so it needs its own pull request. |

## Waiting on the owner

1. Check that the live install's placement backlog drains after the daily cap resets. Then decide whether to raise the cap or shorten the placement prompt.
2. A paid budget for the live evaluation. Nothing is spent without it.
3. Confirm the rights review, including the two site images, and turn on private vulnerability reporting.
4. The full readiness requirements text, and the settings shape for a provider per job.
5. Whether a larger local model may be downloaded for free local quality checks.
6. Whether to add `govulncheck` and `actionlint` to CI.
7. A cloud budget, and the data and provider policy in [cloud.md](cloud.md), before any cloud launch.
8. Whether the live install's usage numbers stay public in [cost-benchmark.md](cost-benchmark.md).

Done: `NOMISO_REQUIRE_DB=1` is set on the live install, and the retired `NOMISO_LLM_MODEL_DIGEST` is removed there (16 Dec 2026). The `.tastemaker/` design notes were removed from the repository.
