# M0 report: capture feasibility

**Status: M0 closed on 9 Dec 2026, founder run deferred.** Done:
- docs verified,
- stub built, tested and hosted (`docs/HOSTING.md`),
- Claude Code and Codex hooks verified,
- test kit written,
- Tushar's solo pilot (runbook step 0): one Claude and one ChatGPT connector, one sync in each.

Tushar decided on 9 Dec 2026 to build M1 to M3 first and run the founder tests later (`docs/archive/M0-runbook.md` steps 1 to 6, on the hosted stub or on M1). The founder run with Akshay and Akhil has not happened. **Rows marked Yes hold for Tushar's account and plans only** (Claude Ultra, ChatGPT Pro). Everything else that depends on the run is marked untested. The gate verdict and the go/no-go decision come after that run.

## Summary

- **Claude works** on Tushar's Ultra account: sign-in, both tools listed, `sync_research` saved, and the connector was already on in a new chat. Claude refreshed its 1-hour token by itself. Both tools default to "Needs approval", but in Auto mode Claude ran the write without asking.
- **ChatGPT works on Pro**, even though OpenAI's help center lists custom MCP servers only for Business and Enterprise/Edu. Sign-in and one write worked; ChatGPT asked "Allow ChatGPT to use Nomiso M0?" before the write. **Plus is still the open risk.** If Akshay or Akhil is on Plus and can't add the server, route B (paste) is their ChatGPT route, as the PRD already plans.
- **Claude Code hooks** work. `Stop` and `SessionEnd` both deliver `transcript_path`, the transcript is readable, and the final reply is already in it at `Stop`. An interactive `/exit` gives `reason: prompt_input_exit`.
- **Codex hooks** work once the project and each hook are trusted, but not from a linked git worktree: there Codex reads hooks from the main checkout. `/exit` only disconnects a Codex session, so `SessionEnd` comes later; capture on `Stop`.

## Matrix

The source of truth is `docs/archive/M0-matrix.md`. Its state today:

| # | Capability | Result | Evidence |
|---|---|---|---|
| 1 | Claude web/desktop: custom connector, read and write tools | **Yes** for Tushar (Ultra). `search_brain` listed, not called yet | `m0-results/checklist.md`, `raw/calls.jsonl` |
| 2 | Claude: OAuth handshake completes against our server | **Yes** for Tushar, including a token refresh | `raw/oauth.jsonl` |
| 3 | Claude: asks for confirmation before a write tool | Default "Needs approval". **No prompt in Auto mode**; Manual mode untested | `m0-results/checklist.md` |
| 4 | Claude mobile: connector usable | **Untested** | runbook step 5 |
| 5 | ChatGPT web: custom connector | **Yes on Pro** (Tushar). Plus untested. Docs: Business and Enterprise/Edu only | `m0-results/checklist.md` |
| 6 | ChatGPT web: write tool works on our plans | **Yes on Pro** (Tushar). Plus untested | `raw/calls.jsonl` |
| 7 | ChatGPT: OAuth handshake completes | **Yes** for Tushar. Refresh not seen yet | `raw/oauth.jsonl` |
| 8 | ChatGPT: asks for confirmation before a write tool | **Yes** | `m0-results/checklist.md` |
| 9 | ChatGPT mobile: connector usable | **Untested**. Docs: "No - web only" for connecting | runbook step 5 |
| 10 | Claude: sync from earlier chats today | **Untested** | runbook step 4 |
| 11 | ChatGPT: sync from earlier chats today | **Untested** | runbook step 4 |
| 12 | Claude Code Stop hook | **Yes** | `m0-results/hooks.md` |
| 13 | Claude Code SessionEnd hook | **Yes**, for `-p` and for an interactive `/exit` | `m0-results/hooks.md` |
| 14 | Codex hooks | **Yes** in a plain clone. Not loaded from a linked worktree | `m0-results/hooks.md` |
| 15 | Go MCP SDK | **Yes** (v1.9.1) | `docs/archive/M0-notes.md` §1 |
| 16 | modernc.org/sqlite FTS5 | **Yes** (v1.64.0) | `m0/fts5/fts5_test.go` |

Sync reliability, the paste route and the gate per founder are all **untested**. After the run, `go run ./m0/summarize` produces those tables from `m0-results/`.

The pilot was one untimed sync per tool, so it adds nothing to the sync-reliability table. Its three `sync_research` calls (Tushar: two from Claude, one from ChatGPT, all before 17:16 UTC on 9 Dec) are in the server's `calls.jsonl`, which `summarize` counts per person and tool. Subtract them from Tushar's server-side counts. A stub restart does not clear them: the logs are files on the server's data volume.

## Gate (PRD section 17), per founder

| Person | Best route | Passes? |
|---|---|---|
| Tushar | untested | untested |
| Akshay | untested | untested |
| Akhil | untested | untested |

## PRD statements that turned out wrong

Items 1 to 12 are in `docs/archive/M0-notes.md` under "PRD corrections", with sources. In short:

1. ChatGPT custom MCP servers are documented only for Business and Enterprise/Edu. "Developer mode" is no longer a step (§3, §4). In the pilot, Pro could add one and write to it.
2. The auth spec is missing several requirements:
   - a 401 with `resource_metadata`,
   - path-suffixed protected-resource metadata,
   - `resource` set to the full MCP URL,
   - refresh-token rotation,
   - `iss` in every authorization response,
   - `offline_access` (§9).
3. MCP 2026-07-28 deprecates DCR in favour of CIMD (§9).
4. Every tool needs both `readOnlyHint` and `destructiveHint`, not only read tools (§8).
5. ChatGPT asks for confirmation on every write in every new chat. That counts against the 30-second target (§17).
6. Claude Free allows one custom connector. On Team, an Owner adds the connector and each member signs in (§3).
7. Codex project hooks need project trust and a manual review of each hook (§11.1). In a linked git worktree they are read from the main checkout, not the worktree.
8. SessionEnd timing budgets are 1.5 s for Claude Code and 1 to 3 s for Codex. Both fire on extra occasions (§11). Codex `/exit` only disconnects, and `SessionEnd` followed under a minute later; the docs allow up to 30 minutes.
9. The Go version needed is 1.26, not 1.23 (README, AGENTS). Already fixed.
10. A bare `sk-` secret pattern matches ordinary words. Use anchored regexes (§10.3).
11. Two cited source URLs have moved (§4).
12. The "most common stumbling block" quote is not on any current Claude page (§9).

Found while building and testing:

13. **Cloudflare quick tunnels do not support SSE.** Any dev or test setup behind a quick tunnel must use stateless JSON responses. The stub does. Production behind a real domain is not affected.
14. **The PRD has no paste-route extraction prompt.** One is written in `docs/archive/prompts/M0-extract.md` for M1 to reuse.
15. **"5 real chats" (PRD §17) conflicts with "no real research data in M0" (AGENTS.md).** The runbook uses the made-up chats from step 3 by default. Real chats are optional, and only counts are recorded.
16. **Claude Code's transcript already held the final reply at `Stop`**, and the payload also carries `last_assistant_message`. PRD §11.2's design holds, and `last_assistant_message` gives a cheap fallback.

## Recommendation

**Decision (Tushar, 9 Dec 2026): proceed to M1 without waiting for the gate.** The pilot showed route A working in Claude (Ultra) and ChatGPT (Pro) for one founder. The gate itself is still open: it needs every founder's results, so the founder run must happen before daily use (M1's "done when").

What the founder run can still change:

| If the founder run shows | Then |
|---|---|
| Route A in Claude passes 8/10 in under 30 s for all three | Nothing: M1 as built, with route B as the ChatGPT route for anyone whose plan can't write |
| It fails for anyone, and the paste route also fails for them | Follow PRD section 17 and evaluate route E before daily use |

Changes to the M1 plan, whatever the run shows:

1. **Auth:** add CIMD, keeping DCR as a fallback. Implement every item in correction 2. Test against Claude and ChatGPT before real data.
2. **Transport:** stateless Streamable HTTP with JSON responses is enough for the seven tools. Prefer it in M1, because it removes session state and works behind any proxy.
3. **Tools:** set all four annotations explicitly. Keep ignoring unknown arguments such as `author` instead of rejecting them, so a call isn't wasted.
4. **Route B moves up** if ChatGPT can't write. The paste box and its extraction prompt become the main ChatGPT route, not a fallback.
5. **Hooks:** `nomiso hook install` must print the Codex trust steps, and install Codex hooks where Codex reads them: the main checkout's `.codex/` for a linked worktree, or user level. `nomiso doctor` must detect untrusted or unreviewed hooks. For Codex, capture on `Stop`; treat `SessionEnd` as late and optional.
6. **Timing:** in Claude, either "Always allow" for `sync_research` once trust is established, or Auto mode, which ran the write without a prompt in the pilot. In ChatGPT a confirmation click per chat can't be avoided.

Security gaps that are acceptable in the dummy-data stub and must be closed in M1. They come from the PR #1 review, and each was checked against the code:

7. **Enforce scopes.** In the stub, a token with only `read` can still call `sync_research`. M1 checks `write` on every write tool. The stub doesn't, so that a client asking for less doesn't fail the test.
8. **Accept only known redirect URIs at registration.** The stub accepts any client name and any https redirect, and shows that name on the sign-in page, so a crafted link could pose as Claude. M1 accepts only the documented Claude and ChatGPT callbacks, plus loopback for the CLI.
9. **Harden sign-in.** Rate-limit sign-in attempts (PRD §9: 60 a minute per person, and stricter for failed logins). The stub stores passphrases as plain SHA-256. M1 stores no passphrases at all, see "Sign-in decision for PRD v0.3" below.
10. **Enforce `resource`.** The stub only logs it, deliberately, to see what clients send. M1 rejects a mismatch with `invalid_target`, and checks the token audience on every call.

## Sign-in decision for PRD v0.3

Decided by Tushar on 9 Dec 2026. It replaces the passphrase login in PRD §6 and §9. The M0 stub keeps its passphrases, because it is throwaway and M0 tests whether the assistants can connect, not how a person proves who they are.

**M1 signs people in by email: a magic link and a 6-digit code in the same message.**

- The person enters their email on the Nōmiso sign-in page. Only the three registered founder addresses are accepted. Any other address gets the same "check your email" page and no mail, so the page does not reveal who is registered.
- The email carries a link and a 6-digit code. Either one completes the sign-in.
- **Why the code as well:** the link may open in a different browser from the one that started the connector setup, for example the mail app on a phone while Claude is open on the laptop. The OAuth redirect would then land in the wrong browser and fail. Typing the code into the tab that is already open avoids that.
- A link opened in a different browser only confirms the sign-in and tells the person to return to the first tab, which continues by itself. It never completes the OAuth redirect there.
- Link and code are single use, expire after 10 minutes, and are stored only as hashes.
- Limits: 5 emails an hour per address, 5 wrong codes per request, then the request is dead.
- OAuth between the assistants and Nōmiso does not change. This is only the step where a person proves who they are. The web interface and `nomiso login` use the same step.

What this changes in the PRD:

| PRD v0.2 | PRD v0.3 |
|---|---|
| §6 `people.pass_hash` (bcrypt) | Removed. New table for pending sign-ins: email, link hash, code hash, expiry, attempts, the OAuth request it belongs to |
| §9 "signs in once with their One Brain email and passphrase" | Email magic link plus code |
| §3 prerequisites | Add: an email-sending service, and SPF and DKIM records on the domain so the mail is not treated as spam |
| §14 delivery by Slack or SMTP | The same email service can send the digest |
| §19 open questions | Add: which email-sending service |

Considered and not chosen: Google sign-in (no email service needed, but a Google Cloud project and one more outside dependency) and passphrases (nothing to set up, but someone has to hand them out and the server has to store them).

## Closing M0

- **Done:** the probe hooks (`.claude/settings.json` and `.codex/hooks.json`) are removed in the PR that closes M0. `scripts/hook-probe.sh` stays for re-tests; the two files can be restored from git history.
- **Next:** update the PRD to v0.3 with the corrections above before any M1 code.
- The hosted stub keeps running for the deferred founder run. Remove it as in `docs/HOSTING.md` once that run is done.

## Limits of the sync test

The sync test is a best case. The chats are short and made up, with clean, structured content. Passing the gate is necessary, but it does not measure real capture coverage. That is measured in the trial (PRD §18).

## Untested, and why

- Akshay's and Akhil's accounts and plans: every row 1–11 for them, sync reliability, the paste route and the gate. Pending the founder run.
- For Tushar: phone apps (rows 4, 9), earlier chats (rows 10, 11), a `search_brain` call, a Claude prompt in Manual mode, and a ChatGPT token refresh.
- ChatGPT Plus.
- Claude Code `SessionEnd` from `/clear` and `/resume`.
