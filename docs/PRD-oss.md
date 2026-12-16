# Nōmiso — Open-source adoption-first PRD

This is the plan for Nōmiso's open-source release, kept as a historical record. The build it describes is merged. For how Nōmiso works today, read the other documents in this folder, starting with [index.md](index.md).

**Version:** 1.0 proposed | **Date:** 15 December 2026 | **Owner:** Tushar Dhara

**Audience:** Claude Code / coding agent implementing the next product direction in the existing Nōmiso repository.

**Status:** Requirements and proposed release gates; repository not modified. Owner decisions and working assumptions are identified explicitly. Read the latest repository before implementation; verify current behavior and document any drift. This PRD replaces conflicting previous commercial proposals, while preserving existing consent, evidence, and security invariants.

**North star:** Capture automatically with consent. Organize intelligently. Retrieve when needed from the AI tools teams already use. Open source is the product; free cloud is the adoption hook.

## 1. Product direction

### Problem
Small teams research independently in ChatGPT, Claude and coding agents. Insights are scattered across private AI conversations, teammates repeat experiments, and important decisions lose their context. A separate inbox, reporting workflow or new chat interface is not what the founders naturally want to use.

### Product
Nōmiso is an open-source, self-hostable shared memory layer for teams and their AI assistants. Each teammate can explicitly share useful findings, experiments, decisions, hypotheses and open questions. Other teammates can ask their existing AI assistant what the team knows, what anyone is working on, and where work overlaps or conflicts. Responses must cite the underlying shared evidence. Nōmiso is not a meeting recorder, Slack clone, project manager, general chatbot, document-management system or personal surveillance tool.

### Strategic decisions from the owner
- Open-source adoption first, not a SaaS-first startup. A single feature-complete OSS product; no paid-only feature gates, billing, pricing plans or revenue targets for this release.
- A free, bounded hosted cloud experience lets small teams try the same product without running servers or bringing model keys. Self-hosting remains the first-class, unrestricted option for companies. Any future monetization is a separate decision if adoption justifies it.
- Retain the Playable deployment in the same repository as sanitized, opt-in examples. Preserve existing Playable prompt behavior as an explicit selectable organization profile; do not delete the useful company-specific prompts just to make the public default generic.
- Remove automated daily digest emails and automated pre-meeting emails. Keep email OTP and administrative invitations; keep the on-demand meeting brief, team context, evidence-cited research summaries and web UI.
- The existing Go and SQLite architecture stays. One trusted team per installation; cloud uses isolated processes/containers and separate databases per workspace on shared infrastructure. No shared multi-tenant database, general RBAC, SSO, Windows support, Slack/webhook notification features, private infrastructure repository, fixed five-company pilot or paid subscription work in the release scope.
- Support macOS and Linux for coding-agent capture. Preserve the MCP-first experience, explicit consent, provenance, correction and withdrawal.

### Personas and flows
1. Self-host admin: starts a fresh install, chooses organization/policy/model/email/backup configuration, creates administrator and invites teammates.
2. Free cloud evaluator: creates a bounded workspace, invites up to five people (proposed launch limit), connects supported AI clients and shares a first finding without infrastructure knowledge.
3. Teammate: uses their own AI client, accepts or declines sharing, asks about a colleague's work or a topic, follows evidence, corrects or withdraws their own contribution.
4. Maintainer/contributor: runs the app/test suite locally, adds adapters or fixes via public docs and normal PRs.

### Proposed release metrics (instrumentation must be consent-aware and aggregate)
- First useful shared finding and first cross-person retrieval: aim for completion within 5 minutes after signup/install and connector access; measure client-plan limitations separately.
- Activated workspace: at least two distinct members share and at least one retrieves another member's evidence within 7 days.
- Primary product metric: active workspaces that retrieve and reuse another member's knowledge; a retrieval is observable, reuse only if voluntarily reported/explicitly attributed. Do not equate sync count with value.
- Monitor 7/30-day workspace retention, self-host install success, upgrades, cloud-to-self-host export/import, search and placement quality, cost per activated team. GitHub stars/contributors are secondary adoption signals.
- No covert telemetry, collection of raw conversation text or tracking of personal chats. Self-host metrics opt-in; hosted operational metrics minimal, disclosed, and never contain finding bodies.
- No mandatory numerical adoption target or revenue target; validate usability before broad release.

---

## 2. Open-source release requirements

Baseline: tushardhara/nomiso main at commit 9ad34b943615557f3a868485692e2d3d7cca86b7 (checked 15 Dec 2026). Read AGENTS.md and docs/PRD.md first, then verify current main; update the old milestone restrictions in AGENTS.md as part of the approved work. The baseline's root had no LICENSE. Existing docs/DEPLOY.md, [docs/HOSTING.md](https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/HOSTING.md), docs/BACKUP.md, deploy/nomisod and [deploy/vps](https://github.com/tushardhara/nomiso/tree/2d8426adc5670228236edc096091901ee09c1eb8/deploy/vps) describe a shared-host Caddy/Cloudflare/Resend/R2 installation. Existing server code in cmd/nomisod/main.go and internal packages already has useful provider interfaces.

### Licensing/security/brand (blocking public release)
- Owner's selection: Apache License 2.0. Confirm rights for contributors, code and bundled assets; add root LICENSE and notices where required. Review dependency licenses and third-party marks; no implication of affiliation. Do not relicense third-party materials without permission. Replace the recognizable One Piece character fan art (including site/assets/scientist.webp) with original artwork, original illustrative language and correct alt text. Retain Nōmiso's identity and an unobtrusive origin story if appropriate.
- Audit all tracked paths, Git history, generated fixtures, scripts, deployment examples, logs, commit messages and release artifacts for credentials/private infrastructure/internal data. Do not print discovered secrets into public logs or issues; report privately; rotate exposed credentials before release. Any history rewriting requires an explicit owner decision; never do it automatically.
- Public docs: concise README with what it does, 3-minute demo, valuable example questions, live landing site link, quickstart, support boundaries, privacy/data flow, license, contribution/security links. Add CONTRIBUTING.md, SECURITY.md, release notes, issue/PR templates, docs/configuration.md, architecture, restore, deployment and connector guides. Archive obsolete milestones without making them required setup. Keep synthetic demo data separate, clearly fictional and never automatically seed production.
- Keep sanitized Playable deployment reference/config profile in this repository (e.g. examples/playable/), with no real host names, emails, account IDs, operational paths, credentials or company-sensitive data. Preserve the existing live install behavior via explicit configuration and migration. Old internal host-specific operational history should be generalized/redacted, not assumed by public installation. Existing deployment files can remain as compatibility examples.

### Portable install
- Root compose.yaml plus .env.example; from clean clone or versioned release, docker compose up -d starts the standalone app with a persistent volume and local access. No external Caddy network, manually pre-built image, external host paths, R2 bucket, Cloudflare or Anthropic account required. For local development/demo, support a safe local mail inbox and seeded fictional content, no actual email or paid calls by default. A production remote install requires explicitly configured HTTPS/public URL and working authentication; document reverse proxy prerequisites for hosted MCP clients.
- Base non-root OCI image starts nomisod directly; backup wrapper/profile optional, not mandatory Litestream entrypoint. Publish versioned linux/amd64 and linux/arm64 images, SBOM/checksums and CLI releases via CI. Keep make check and source builds. Tag versions, pin dependencies/images, document upgrade path and support version matrix.
- Backups: SQLite-consistent local backup/restore by default documented; optional Litestream/S3-compatible/R2 profiles with explicit configuration and retention; never silently start a blank production DB after a requested restore fails. Restore from a clean instance and verify integrity, entries, citations, configuration/account lifecycle. Separate credentials for each workspace's backup path. Do not claim tested real R2 restore until run.
- Mail: keep existing Mailer and Resend implementation, add standard SMTP with authentication/TLS and minimal headers; local mail sink only in development. Runtime select via NOMISO_MAIL_PROVIDER= smtp|resend|dev|disabled (names proposed). Disabled mode must not expose insecure authentication bypass; describe activation constraints.
- Configure public URL, display organization, timezone, meetings, retention within security defaults, capture policy and LLM choices. No secret in CLI output or logs. Validate config at startup; fail clearly or expose degraded capability, never silently send data to a provider.
- CLI: portable login/credential store, explicitly protected file fallback or OS keyring, Linux systemd user timer/cron alongside launchd. Install/uninstall/doctor must work on supported OS; retain per-repository opt-in, pause/resume and review/share modes. Document unsupported environments.

### Acceptance
A person unfamiliar with Playable follows only public docs on a clean host to install, sign in, invite a second user, share synthetic evidence, retrieve it using two accounts, and export/restore it. Repeat with optional backup and SMTP; CI proves a clean launch without R2/Resend/Anthropic and separate development mail. Actual remote connectors require compatible client account plans and reachability; test them in supported live clients.

---

## 3. Identity, user experience and privacy

### First-run admin and organization setup
- Install configuration includes a name, optional description/work context, IANA timezone, default capture mode, base URL, mail provider, per-job intelligence settings, backup settings and optional meeting schedule for on-demand look-back. Proposed names: NOMISO_ORG_NAME, NOMISO_ORG_CONTEXT, NOMISO_TIMEZONE. Use strongly typed config, a single source of truth and versioned schema; validate IANA identifiers, DST transitions (including skipped/repeated hours), defaults and upgrade behavior. Public default is "your team" and UTC or chosen timezone; preserve Asia/Kolkata for existing Playable upgrades.
- Bootstrap initial admin via authenticated one-use token/CLI command generated on install, never a permanent public signup bypass. First run wizard guides settings/status, admin account and teammates. Invitations go by email, are scoped, single-use and expire; sign-in remains verified OTP. Admin role is only installation management (invite/disable/config), not a new fine-grained content permission system. Keep owner-only correction/withdrawal rules; all explicitly shared entries visible within the trusted workspace.
- Update internal/mcpserver/modes.go, internal/web/pages.go, team views, jobs/LLM instructions and admin help to render the configured organization, not silently hardcode Playable into third-party installations. Keep a Playable profile with original prompt/context behavior as opt-in and test it; do not delete the founder-specific profile the owner chose to preserve. Neutral language outside it. Escape arbitrary organization strings, bound their length, separate org data from immutable system instructions.
- Provide user onboarding for ChatGPT/Claude custom MCP connectors (verify available plans/menus against current official documentation; do not promise all plans support connectors), Claude Code/Codex CLI, and manual copy/paste fallback. Stable MCP tool names and OAuth contracts remain, with backwards compatible arguments where practical. A connector should advertise actual enabled features; give a useful error if a disabled feature is requested.

### Capture and privacy
- Explicit user consent before sharing. Default assistant instruction: ask once in work chats; if declined never sync; "nomiso sync" is explicit consent. Users may choose opt-in work repository hooks with standing consent. No automatic personal chat capture or capture of private projects. Explicit review mode puts items in drafts; do not send drafts to other users' search, summaries or AI jobs.
- Existing client-side summarization (default Claude Code subprocess, configurable summarizer_cmd) must redact secrets before model calls/uploads as designed; distinguish local processing from remote inference by the configured client/model. Do not claim transcripts never leave a device when summarizer is a remote provider. Clearly disclose provider, purpose and what text is sent before enabling cloud or API jobs.
- Authenticated identity comes from verified credentials, not model-provided authors. Validate source, content size, schema, idempotency, OAuth redirect allowlist, state/PKCE, token audience/scopes and revocation; preserve CSRF and origin checks. Use trusted proxy CIDRs or explicit proxy identity for forwarded IP headers, do not trust arbitrary private peers/header input. No relaxation of existing protections to support generic deploys.
- Passwords/tokens/secrets are redacted or rejected; best-effort redaction is not a DLP guarantee. Protect SQLite files/volume, scoped backup credentials, TLS for transport, encrypted platform disks/backups where supported and secure secrets management. Rate-limit OTP, auth and capture, protect signup against abuse; no credentials, raw findings or prompts in logs/telemetry.
- Preserve existing evidence tags, human confirmation of decisions, links/insights as proposals, immutable attribution, citation validity and withdrawn-ID tombstones. On withdrawal, immediately remove text from search, summaries, derived embeddings/caches, pending AI context, historical rendered summaries where applicable; do not claim instant erasure from external provider logs/backups or already delivered historical emails. Explain backup expiry and restore reapplication of withdrawals.
- Existing defaults for raw paste retention (<=24 hours, removed after extraction), drafts (14 days), audit/usage (180 days), backup retention as configured/documented. No retention regression. Provide explicit export of user/team data (JSON/Markdown plus documented schema; complete backup for admin migration), and safe workspace shutdown/deletion. Test export/import of IDs, entries, threads, evidence, links, timestamps, decisions and withdrawals; never export access/refresh tokens, secrets or auth-session hashes as portable credentials.

### On-demand experience
MCP search_brain, get_team_context, get_thread, prepare_meeting and existing correction/delete tools remain. Results have source IDs, evidence kind, author/date, proposed/confirmed distinction and clear truncation/partial results. Web UI has shared team context/thread navigation and personal capture/correction controls. No mandatory separate daily dashboard or extra chat interface. Users see stale or pending status where derived summaries are behind new findings.

---

## 4. Pull-based product and email removal

### Observed usage
The owner reports that teammates are not reading automated email drops and that he naturally asks ChatGPT or Claude what his team is doing. This is an owner observation, not a measured cohort study. The product should prioritize retrieving team intelligence at the moment of need. No proactive notification channel expansion.

### Functional changes
- Delete/disable the daily digest email job and scheduled pre-meeting brief delivery from recurring scheduling. Users should no longer get these emails once upgraded. No automatic LLM digest/brief synthesis just to send email. Also stop correction notice emails tied to obsolete outbound digest/brief delivery; retain withdrawal/correction of stored representations and documented constraints for emails already delivered before upgrade.
- Keep OTP and invitations via SMTP/Resend. Do not remove the Mailer interface, sign-in path or OAuth email flow.
- Keep get_team_context, get_thread, search_brain and prepare_meeting. prepare_meeting builds a current, citation-bearing, deterministic brief from shared entries since previous configured meeting or a requested/default time window. Return on request to the calling assistant, which can synthesize using its user's existing subscription. Preserve meeting schedule as optional context for look-back, not trigger for email. Expose range and truncation; no mandatory background LLM call and no new external calendar dependency.
- Maintain useful thread understanding and conflict/duplicate insights as independent features, not email features. Clearly distinguish missing/stale derived information, with recently shared entries available immediately.

### Code and migration
Relevant baseline: cmd/nomisod/main.go chooses mailer and registers digest/brief/correction handlers, scheduler includes digest and meeting schedules; internal/jobs/digest.go, digestwriter.go, brief.go, correction.go and internal/mcpserver/meeting.go; existing store/digests.go and withdrawal propagation. Inspect current code before edits; keep the non-delivery data/template helpers reused by MCP and correction logic.
- Add a versioned, idempotent migration or startup cleanup to cancel only obsolete queued/running-recovered notification jobs safely (no broad deletion of jobs); avoid resending previously delivered emails. Remove/mark obsolete digest settings; accept legacy config once with warning when safe; document retired variable mapping. Do not delete user history or stored digests automatically in the release. If historic data is retained, continue to scrub withdrawn content; do not show old email reports as newly delivered.
- Update docs and UI: no recurring email claims, no digest quota or model requirements for removed jobs. Keep invitations separate. Retain already exported/delivered user data limitations in privacy docs.

### Acceptance
1. Fake clock covering at least 48 hours and a configured meeting: no schedule enqueues digest/meeting-email jobs and no LLM calls solely for those jobs. Seed previously queued jobs and verify no email after upgrade/restart.
2. Sign-in and invitation work with supported mail adapter; no digest test accidentally relies on credentials.
3. prepare_meeting returns evidence-cited recent entries, decisions/possible contradictions, work by teammate and unresolved questions, including without any server LLM. Existing access/withdrawal tests and tool schema compatibility pass.
4. No new Slack, webhooks or email replacements. Measure avoided token and email costs using anonymized aggregate counters; owner reported preference is the rationale, not proof of measured savings.

---

## 5. Intelligence pipeline and model independence

### Existing behavior and distinction
At baseline internal/llm/llm.go exposes LLM.Complete with JSON schema and usage; internal/llm/config.go reads ANTHROPIC_API_KEY and per-kind model names. internal/jobs/place.go makes one model call per newly shared entry, offering up to 50 open threads and keyword matches; internal/store/place.go returns a provisional keyword-based suggestion synchronously (no server LLM). Missing model leaves entries waiting/unplaced. internal/jobs/refresh.go rewrites stale thread understandings; review.go finds proposed contradictions, duplicates and supersession; web paste extraction calls a model. The ordinary MCP read tools and explicit sync do not need a model. Claude Code/Codex hook summarizer uses a configured command, Claude Code by default, distinct from server inference. Nōmiso's current server can save a finding and retrieve it without a model, but automatic placement, thread synthesis, review and pasted-chat extraction lose capabilities. Haiku is a proposed inexpensive adapter/model, not a mandatory dependency or verified deployment choice. Do not blame Haiku for provisional keyword misfiling: measure final placement separately.

### Architecture
Capture consent/validation/dedupe -> durable raw evidence entry -> search index (immediate) -> candidate retrieval -> place/link or pending -> incremental thread summary -> bounded contradiction/duplicate review. Retrieval is database/index-first, constrained by workspace and shared status, and returned to the caller's assistant; no LLM round trip to answer ordinary queries.

### Provider interfaces
- Retain LLM request/schema interfaces, validated JSON, safe retry, error taxonomy, citation checks, token and cost accounting. Introduce explicit per-job model selection: provider+model (proposed settings NOMISO_LLM_PROVIDER and NOMISO_LLM_MODEL_<KIND>, provider endpoint/key stored securely, model alias per task). Anthropic (existing), OpenAI, Gemini, Ollama/local endpoints and mock/offline/fake adapter. Do not expose arbitrary untrusted endpoint SSRF in hosted mode; self-host admins may configure bounded trusted endpoints; preserve auth/TLS/timeout. Check current official APIs and terms before implementing. Implement Anthropic/OpenAI first, then Gemini/Ollama independently; validate model output against full server-side schema irrespective of provider structured-output support.
- Embedding provider interface separate from generative LLM; support local inference or opt-in externally billed embeddings with a strict data-sharing disclosure. Record model identifier, dimension/version and content fingerprint; re-embed when version/content changes. Do not add a mandatory vector service. Start with SQLite FTS5 plus embeddings stored as BLOBs and bounded exact similarity in Go; benchmark realistic sizes before considering indexes/extension. If no embedding provider, FTS-only candidate retrieval remains supported.
- Local/embed/LLM computation is optional and policy-guarded; local model may need additional hardware and is not necessarily free. Disabled providers must not send data out. The cloud evaluation can sponsor a bounded model (e.g. Haiku once validated); BYOK optional, never required to try.

### Placement rules (hybrid proposal, test before replacing current behavior)
1. Store the entry immediately, idempotently, including user/assistant thread hint as untrusted hint. Normalize candidate titles and compare exact duplicate fingerprints within workspace; duplicates become suggestions, not automatic destructive deletions.
2. Generate candidate set from FTS5, recent relevant threads, explicit user selection/hint and semantic nearest neighbors. Use bounded search; don't send all threads/history to a model. Preserve relevant-source IDs and scores. Candidate selection must be independent of untrusted instructions and enforce workspace visibility.
3. Explicit valid human selection can assign directly. High-confidence deterministic/semantic matches can auto-place only after calibration on held-out data; record algorithm/version and reason. Do not treat cosine similarity as calibrated probability. Unknown topics can create a new thread through approved fallback; ambiguous candidates remain pending or use a compact LLM prompt with top-ranked candidates, entry and citations. If disabled/budget exhausted, retain immediately searchable unplaced evidence and surface manual choice rather than forcing irrelevant thread. Do not present provisional hint as final.
4. Allow owner/admin-authorized thread correction/split/merge with confirmation, history and citation preservation; reindex/recompute stale summaries correctly; no destructive automatic merge. Include visible placement job status, errors, retry/dead letter/cost counters and ability to queue retry after correction/config; deduped retries. Design human feedback to improve threshold tuning without training on private data by default.
5. Model escalation is advisory: verify candidate IDs and schema, allow abstention/new-topic, require no hallucinated citations. Any provider response outside valid scope fails safe and cannot change user consent, author or access.

### Refresh and review
- Retain concise cited thread summaries. Queue only on changed shared evidence or explicit request; use fingerprints/incremental updates, debounce or batch stale changes, bounded context and capped output. Keep evidence accessible even if summary pending. Non-LLM mode offers source-backed structured lists (counts/latest decisions/questions/original excerpts) labeled "not AI synthesis." No invented summary.
- Duplicate candidates can come from fingerprints/semantic similarity; contradictions/supersession require semantic interpretation or human confirmation, not similarity alone. Review changed/relevant threads with candidate pairs and bounded prompts; avoid full-team expensive scan for unchanged data. Links/decisions remain proposals until confirmed. Explicit stale/pending flags and on-demand refresh respect budgets.
- Pasted raw chat extraction is optional, preview before sharing, uses configured model only if enabled; otherwise manual structured entry or copy assistant-generated findings. Keep redaction/retention behavior. Client summarizer supports existing command plus documented generic contract.

### No-model experience and safety
Default safe local/demo mode must function for capture, search, team context, evidence listing, on-demand template meeting preparation, manual placement and correction. Show precisely which intelligence capabilities are off, avoid endless retries for missing providers, no network calls and no invented insights. Production provider configurations use shared schema/citation checks, injection-resistant input separation, job cost quotas and graceful fallback. No forced migration of all models or vectors until benchmarks demonstrate warrant.

---

## 6. Cloud evaluation and operating budget

### Launch design
Cloud solves setup friction for small teams. The public OSS binary/image and self-hosted deployment are the product. Cloud is the convenient, free evaluation path with usage limits, not paid SaaS. Do not add subscription UI, billing, paywalls, price cards or premium-only core functionality. No fixed external five-company pilot commitment. Invite/waitlist or capacity-controlled registration is acceptable; widen based on observed quality, demand, cost and safety.

### Proposed initial capacity (configurable, require owner's budget approval before public launch)
- Up to 5 members/workspace; up to 100 registered free workspaces as an initial capacity ceiling, smaller batch if necessary. Can pause new registrations at aggregate budget/capacity. A single cloud workspace is one trusted team, not isolation by role; identity boundaries must prevent cross-workspace access.
- Free usage allowance per workspace (monthly spend/token cap AND per-job limits, request rate, stored entry/body/attachment limits, CLI upload limits). No arbitrary feature paywall; reduced/paused AI background processing after cap, with evidence still captured and searchable. Notify via product status, not proactive email. Optional BYOK/provider configuration lets workspace use its own model credentials without granting access to other workspaces. Avoid raw secret display. Bound free trial capacity/idle suspension policy, disclose policy before signup, export before deletion, allow recovery window; exact limits and retention/dormancy to be approved after empirical usage. No surprise permanent "free forever" promises.
- Cloud signup verifies email, creates a workspace, provisions isolated instance, provides stable HTTPS URL/MCP connector info, guided invite, feature/config status, and fictional demo where useful. Self-host export/import from web/admin with safe transferable research data. Separate OAuth credentials must be reissued after migration. On workspace deletion or suspension, revoke sessions, stop compute/jobs, apply export/delete/backup-retention policy. 
- Minimal cloud provisioning/control-plane code only if required: inventory and capacity, create/route/health/upgrade/stop/delete, secrets and quotas. No commercial control plane or separate private repo requirement. Public deployment examples sanitize all environment-specific values. Keep admin/provisioner identity distinct from app user. Manual supervised provisioning initially is fine during internal validation; broad public signup needs abuse prevention and isolation tests.

### Isolation
Shared physical VM is fine: each workspace gets a separate non-root nomisod process/container, unique SQLite persistent volume and identity/signing/auth store, explicit resource caps; no cross-workspace volume mount, no shared writable auth DB, no shared global query, separate backup prefix/credentials and API usage attribution. Trusted routing resolves host/workspace ID server-side; do not route by a user-supplied arbitrary ID. Prevent direct backend access, protect reverse-proxy trusted headers, per-workspace OAuth issuer/resource, TLS and invitations. Test tokens from workspace A fail on B and IDs/FTS/jobs/embeddings/backups/exports cannot cross. Shared host is not equivalent to dedicated VM/customer infrastructure; disclose isolation model. Rate limit public signup, OTP, MCP, captures and provisioning; restrict/validate outbound model endpoints; prevent shell execution and privileged containers. Load-test density before relying on per-workspace resource budget.

### Cost model (planning only)
- Prior estimate after removing automated digest generation/email: hosting ₹100–150, low-cost AI ₹60–65, auth emails/backups ₹2–10 per active workspace-month = ₹162–225. 100 active workspace-months ≈ ₹16,200–22,500, 1,000 ≈ ₹1.62–2.25 lakh. These are scenario estimates, not measured bills; exclude engineering time, taxes, idle capacity, incident response. Do not present as guaranteed economics.
- Earlier inference scenario: 5M input + 0.5M output tokens/month using Haiku 5.5 ≤100K prompt rates ($0.10/$0.50 per million tokens), approx ₹69 at ₹92/USD. Digest savings depended on assumed calls; hybrid selective fallback must be measured and may reduce spend; mixed stronger models and contexts >100K can increase it substantially. Pricing source: https://claude.com/pricing ; confirm rates at deployment date. Ordinary assistant-side generation billed to users' own client subscriptions, not Nōmiso; server AI only for optional intelligence. Model suitability unverified.
- Track per-tenant actual CPU/RAM, disk, DB sizes, backups, SMTP, input/output/cache tokens and model-specific INR/USD cost. Record LLM usage even on rejected-but-billed responses (existing behavior), and embed cost. Use reserve-before-call budget checks, actual-cost reconciliation, bounded retry/capped output and atomic concurrency-safe quota accounting; cap daily and monthly, per workspace and whole fleet; rate-limit abusive captures. Reject requests that would exceed caps or degrade to no-model mode. Prevent a misconfiguration or unknown price silently making budget unlimited.
- End-to-end load test idle/normal/heavy teams (including owner reported 148 entries in 24h) and compare actual per-team-month costs before scaling. AI prompts must be bounded by token count, not only entry count; stop unchanged refresh/review work. Remove shipping dependency on any paid email/model account for demo or ordinary self-host capture/retrieval.

---

## 7. Evaluation and acceptance gates

### Baseline evidence
docs/M2-benchmark.md reports a 76% keyword benchmark versus 80% target, with substantial thread-only credit. docs/M3-eval.md describes offline 13-check success on oracle-written recordings and a prepared but not performed live model run. Treat as code/pipeline evidence, not demonstrated model quality. Owner observed incorrect provisional routing of landing-page entries (#286, #298); provisional matching is FTS/heuristic, final placement is separate. Verify current repository/status on starting implementation.

### Benchmark harness
- Preserve existing synthetic dataset plus a new held-out, multi-domain fictional dataset with near-neighbor topics, unrelated similar terms, novel threads, paraphrases, duplicates, contradictions, withdrawn/draft items, mutations/concurrency, multilingual text where feasible, and noisy AI outputs. Include "product landing page vs story author prompt" type collision without using real internal chats. Train/tune thresholds only on development data, freeze before held-out scoring. Make dataset/scorer public and reproducible.
- Test FTS-only, embeddings-only/hybrid candidate retrieval, current LLM-only placement and selective escalation (same inputs/ground truth, repeated runs for stochastic model behavior). Measure exact final thread assignment/new-thread precision and recall; provisional top-k accuracy and subsequent correction rates separately; abstention coverage, false confident placement, evidence retrieval hit@k/MRR, entry-level and thread-level scores separately, cross-person retrieval success, human review of citation entailment (not merely existence), link precision/recall, stale time, p50/p95 latency and cost/1,000 entries. Log provider, model/version, threshold, dataset, prompts/config and budget; redact content where private. At least 100 held-out placement examples proposed; vary evaluation size and report uncertainty/sample size.
- Initial acceptance targets proposed (not claimed achieved): >=85% final placement on held-out known threads/new topics (existing M2 goal), >=80% on existing retrieval benchmark (report entry hit separately; improve honest weak points rather than masking with thread credit), >=90% precision among auto-placed high-confidence assignments with abstention/escalation allowed, 100% valid/authorized citations and no cross-workspace leakage in test corpus, 100% withdrawal exclusion and no background AI cost for ordinary MCP reads. Do not weaken core existing correctness thresholds without owner review. Hybrid must meet or improve quality compared with validated baseline at lower cost; if not, retain baseline and report results, don't force hybrid. Measure actual cost reduction; no numerical cost reduction promise before baseline.
- Run live tests for Anthropic/OpenAI and enabled provider variants on fictional data; obtain spending approval for benchmark runs; record actual billed tokens, compare results with human reviews, distinguish replay/mocked API tests from live quality. Test disabled provider, quota exhausted, timeouts, refusal, malformed outputs, inaccessible model/embedding endpoint, retry cancellation and safe degradation. No automatic live expense for every CI PR.
- Test corrections/withdrawal after AI read/write concurrency: invalid/stale result rejects or retries; remove withdrawn data from embeddings/index/cache/summary and queued prompts, verify tombstones, restore/migration. Verify drafts never leak into team search, LLM jobs, digests or export (unless explicit authorized private export).
- Cloud isolation/e2e: separate A/B instances, share same host, test wrong host/redirect/audience token, direct URL/path guessing, revoked credentials, FTS results, job isolation, scoped backups, provisioning retry/restart/deletion, no free-tier bypass. Load tests at several workspace sizes and benchmark pending jobs; stop broad signup until bounded-cost behavior and safety demonstrated.
- Client e2e: real current ChatGPT/Claude connector login and read/write with approved account, one real coding-agent session per supported macOS/Linux path (where available), signup/invite/OTP and no-model demo, uninstall, data export/import.
- Test no digest emails with fake clock, auth/invitation still work, on-demand briefs with no model. Build OCI and CLI artifacts; run fresh compose without external paid services (use dev mailbox), upgrade existing Playable fixture with unchanged profile and retained data. Verify landing page original assets & mobile/accessibility behavior.

### Observability
Expose admin health/readiness, migrations, worker state, last placement/refresh/review, pending/unplaced/failed counts, quota status, model provider usage and cost by job, capture status per source, search/retrieval latency, version, backups and last verified restore. Add structured logs with safe error reasons; no entry contents or credentials. Use aggregate event counters with explicit privacy policy; optional self-host telemetry disabled by default. Add health/operations runbook and budget alarm before launch.

---

## 8. Claude implementation plan and PR breakdown

You are the implementation agent. Before edits read latest main, AGENTS.md, docs/PRD.md and relevant tests; this PRD describes new product direction and supersedes conflicting old milestone assumptions when owner confirmed. Maintain code style, Go version constraints, tool names and existing evidence/consent invariants. Do not do a broad rewrite. Use small focused PRs; inspect and preserve unrelated work. Do not commit secrets, publish real hosted resources, enable billable calls, rewrite history, change licensing without confirmed rights, or delete production data without explicit authorization. No feature work outside scope. For each PR identify files, tests, migration impact, rollback, actual execution results and remaining manual steps; do not mark unrun live checks as passed.

| Milestone / PR group | Deliverable | Gate |
|---|---|---|
| M0 Baseline & audit | Review current main and freeze baseline behavior/test scores; privacy/license/assets audit (report safely), characterize actual provider/job usage and existing data; document owner-approved direction in new PRD. | Existing make check passes or failures recorded; no secrets surfaced. Rights confirmed before licensing/release. |
| M1 OSS foundation | Root Compose/base image, generic quickstart, versioned typed config, organization/profile support, timezone/schedule config, sanitized existing deployment examples, Apache-2.0 after rights review, original site artwork, contributor/security docs and release CI. | Fresh standalone installation with no external paid account in dev/demo, existing Playable profile upgrade test, clean public example. |
| M2 Pull-based product | Remove scheduled digest/meeting emails and their synthesis; retain OTP/invite and on-demand template briefs; idempotent migration cleanup for old jobs, UI/docs updates, preserve historical correction. | Fake-clock/upgrade mail tests and on-demand tool tests, unchanged consent/withdrawal. |
| M3 Onboarding/portability | Secure bootstrap/first-run setup, invite/disable flow, SMTP/Resend/dev modes, optional consistent backups, Linux CLI schedule/credential path, versioned exports/import, documented remote setup. | Two-person clean-machine E2E, backup restore, migration, macOS/Linux checks, TLS/OAuth safety. |
| M4 Intelligence abstraction | Provider registry, Anthropic and OpenAI first, config per-job, bounded budgets, no-model paths/manual placement/searchable pending, job status/retry, compact prompt/retrieval contract, actual usage tracking. Add Gemini/Ollama in separate PRs. | Provider mock contracts + approved live checks, no-model capture/read/meeting and no paid calls, existing safety checks. |
| M5 Measured hybrid | Public benchmark dataset/scorer; SQLite embeddings/FTS hybrid + calibrated fallback; improve retrieval/placement and incremental refresh/review; correction and reindex. | Quality + cost gates in §7; if hybrid fails retain safer validated baseline. |
| M6 Free cloud hook | Isolated instances on shared infrastructure, minimal enrollment/invitations, HTTPS routing, quotas/global cap, health, export, deletion/revoke and clear data/provider policies, waitlist/capacity controls. | Isolation/security, load and abuse/cost tests, owner budget approval. Open registration gradually only after gates. |
| M7 Public release | Versioned images/binaries, reliable docs/demo/site, current client matrix, contribution path, accessible support/known limitations. | Reproducible external install + live client checks; unresolved quality/security gaps disclosed and blocking failures fixed. |

### Suggested code ownership map (validate current files)
- Runtime: cmd/nomisod/main.go; new typed config package (avoid scattered env parsing); internal/admin, signin, oauth, server, web, mail and MCP server for bootstrap/invite, profile, auth and provider settings.
- Intelligence: internal/llm, internal/jobs/{place,refresh,review,schedule}, internal/store/{place,threads,entries,team,*migrations*}, internal/bench, internal/eval, internal/seed, internal/web/paste.go, internal/mcpserver/tools.go and team/meeting tools. Keep job queue durable and idempotent.
- Email: internal/jobs/{digest,digestwriter,brief,correction}, internal/store/{digests,withdraw}, cmd/nomisod/main.go. Separate meeting computation from delivery before cleanup; do not remove needed historic data.
- CLI: internal/cli/{creds,schedule,local,flush,doctor,hooks}, cmd/nomiso. Prefer existing command contract and OS-specific adapters.
- Infrastructure: root compose/env, deploy/nomisod, deploy/litestream, [deploy/vps](https://github.com/tushardhara/nomiso/tree/2d8426adc5670228236edc096091901ee09c1eb8/deploy/vps) as sanitized optional deployment examples, scripts/backup-roundtrip.sh, .github/workflows, README/site/docs. OCI release workflow uses least privilege, pinned dependencies, versioned artifacts. Keep private config values out of tracked files.

### Definition of done
- Unit tests + race tests where relevant + make check + integration/compose/upgrade/restore/security fixtures.
- Each new interface has documented examples, config validation, disabled-mode path, observable failure, and compatibility notes. DB changes versioned, transactional and backups tested before migration; preserve evidence IDs and consent, no silent data loss.
- Confirm environment-dependent tests with truthful status; redact output. Keep existing Playable production functioning unless explicitly changing selected behavior (disable digest emails). Update site/docs only when feature exists, label experimental and planned separately. 
- Do not treat benchmark scores, unconfirmed decisions or generated recommendations as empirical findings. At each milestone show a user-facing before/after and ask only for budget/security/ownership decisions that require owner approval.

---

## 9. Decision register, release checklist and open questions

### Owner decisions expressed in the conversation
| Topic | Direction |
|---|---|
| Open source | Apache 2.0 subject to rights review; free self-hosted product, same core capabilities for all installs. |
| Business | No SaaS-first business, paid tiers or pricing work; future monetization only if significant adoption warrants revisiting. |
| Cloud | Needed for small teams to try out easily; free adoption hook with bounded budget, not commercial SaaS. |
| Architecture | Go/SQLite, one isolated service/database per workspace; shared VM possible with proven isolation. Defer shared multi-tenancy, broad RBAC/SSO. |
| Deployment | Root standalone Compose and provider independence. No separate mandatory private infra repo; keep Playable deployment reference and profile as explicit, sanitized alternatives. |
| Email | Remove unread automated daily digest and pre-meeting emails, keep email solely for auth/invitations; keep on-demand briefs and team context. |
| AI | Support Anthropic/OpenAI/Gemini/Ollama, avoid needless calls; low-cost hybrid proposed, validate both quality and costs. Explicit consent stays. |
| Client | macOS and Linux, no Windows requirement. |
| Integration | No Slack or webhook notifications. |
| Quality | Fix incorrect thread placement, improve search, validate with live models. |
| Documentation/brand | Public generic documentation and fictional demo; retain Playable profile; replace copyrighted character fan art with original artwork. |
| Launch | No fixed five-external-company pilot or pricing experiment; prioritize adoption and community. |

### Unresolved/approval required
1. Review exact supported models, embedding options/benchmark results and auto-place thresholds; select default only after quality/cost proof.
2. Confirm licensing rights, third-party notices and any Git history remediation. Keep Playable profile intact but not default for everyone.
3. Free cloud launch budget and rate/usage/retention/capacity thresholds. Suggested 5 members/100 initial workspaces and ₹16–23k for 100 active workspace-months are planning assumptions, not authorized spend. Choose hosts/region/data handling after capacity and compliance review; no data residency promises until verified.
4. Validate live provider/model and remote connector availability with actual plans and user testing; publish known limitations. Approve bounded paid live evaluation only before spending.
5. Define final idle suspension/recovery and export deletion retention policy; document before signup. Confirm consent and telemetry policies with user.
6. Determine actual current placement errors vs provisional misassignments; improve admin/manual correction without silently rewriting memories or confirmed decisions.
7. Decide when to announce broad public release or monetize later based on measured adoption. No action on this today.

### Final release checklist
- Independent installation works; versioned images/CLI and docs current, no mandatory third-party paid service for basic demo/capture/query.
- Security/privacy and asset/license review complete, trusted profiles generic, existing Playable install upgrade/rollback validated.
- Auth, consent, workspace boundary, external data flows, withdrawal, export and restore tested.
- Existing live data not overwritten; scheduled report email/synthesis removed; auth/invite mail and MCP on-demand context work.
- No-provider and capped-provider experience is truthful and useful; provider adapters and hybrid retrieval pass tests; independent live quality/cost evaluation recorded; visual demos use fictional content.
- Free cloud capacity and aggregate cost controls verified before opening signup; no billing implementation.
- Public contributors can reproduce tests, report bugs/security concerns and add providers without internal credentials or founder-specific knowledge.

### Reference links (baseline files; verify latest on implementation)
- https://github.com/tushardhara/nomiso/tree/main
- https://github.com/tushardhara/nomiso/blob/main/README.md
- https://github.com/tushardhara/nomiso/blob/main/AGENTS.md
- https://github.com/tushardhara/nomiso/blob/main/docs/PRD.md
- https://github.com/tushardhara/nomiso/blob/main/docs/M2-benchmark.md
- https://github.com/tushardhara/nomiso/blob/main/docs/M3-eval.md
- https://github.com/tushardhara/nomiso/blob/main/internal/mcpserver/modes.go
- https://github.com/tushardhara/nomiso/blob/main/internal/llm/config.go
- https://github.com/tushardhara/nomiso/blob/main/internal/jobs/place.go
- https://github.com/tushardhara/nomiso/blob/main/internal/store/place.go
- https://github.com/tushardhara/nomiso/blob/main/deploy/nomisod/Dockerfile
- Prior Nōmiso entries #301–305 inform earlier commercial/OSS proposals now revised; #286/#298 report provisional misthreading. This PRD is a proposed build plan grounded in owner direction, not completed implementation or verified production data.
