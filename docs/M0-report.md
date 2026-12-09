# M0 report: capture feasibility

**Status: interim (9 Dec 2026).** Everything an agent can do is finished:
- docs verified,
- stub built and tested,
- Claude Code hooks verified,
- test kit written.

The founder tests in `docs/M0-runbook.md` have not been run. **Every row that depends on them is marked untested.** The final verdict on the gate and the go/no-go decision come after that run.

## Summary

- **Claude:** every documented requirement for a custom connector is implemented in `m0/stub` and covered by tests. Claude Pro allows custom connectors. Whether the handshake works against the real Claude is **untested**.
- **ChatGPT:** this is the main risk. OpenAI's help center lists custom MCP servers only for Business and Enterprise/Edu. The founders are believed to be on Plus, which is unconfirmed. If Plus can't add the server, route B (paste) is the ChatGPT route, as the PRD already plans.
- **Claude Code hooks** work. `Stop` and `SessionEnd` both deliver `transcript_path`, the transcript is readable, and the final reply is already in it at `Stop`.
- **Codex hooks** are not verified yet. The repo's hooks only run once a person has trusted the project and then each hook.

## Matrix

The source of truth is `docs/M0-matrix.md`. Its state today:

| # | Capability | Result | Evidence |
|---|---|---|---|
| 1 | Claude web/desktop: custom connector, read and write tools | **Untested** | runbook step 1 |
| 2 | Claude: OAuth handshake completes against our server | **Untested** live. The stub implements every requirement in the Claude docs, and its tests pass | `docs/M0-notes.md` §2, `m0/stub` tests |
| 3 | Claude: asks for confirmation before a write tool | **Untested**. The default is not documented | runbook step 1 |
| 4 | Claude mobile: connector usable | **Untested** | runbook step 5 |
| 5 | ChatGPT web: custom connector | **Untested**. Docs: Business and Enterprise/Edu only. "Developer mode" is no longer a step | runbook step 2 |
| 6 | ChatGPT web: write tool works on our plans | **Untested**. The docs don't mention Plus or Pro | runbook step 2 |
| 7 | ChatGPT: OAuth handshake completes | **Untested** live. Implemented to the OpenAI docs: S256, `iss`, `resource`, DCR, `offline_access` | `docs/M0-notes.md` §3 |
| 8 | ChatGPT: asks for confirmation before a write tool | **Untested**. Docs: yes, by default, in every new conversation | runbook step 3 |
| 9 | ChatGPT mobile: connector usable | **Untested**. Docs: "No - web only" for connecting | runbook step 5 |
| 10 | Claude: sync from earlier chats today | **Untested** | runbook step 4 |
| 11 | ChatGPT: sync from earlier chats today | **Untested** | runbook step 4 |
| 12 | Claude Code Stop hook | **Yes** | `m0-results/hooks.md` |
| 13 | Claude Code SessionEnd hook | **Yes** for `-p`. Interactive `/exit` untested | `m0-results/hooks.md` |
| 14 | Codex hooks | **Untested**. Skipped because the project was untrusted | `m0-results/hooks.md` |
| 15 | Go MCP SDK | **Yes** (v1.9.1) | `docs/M0-notes.md` §1 |
| 16 | modernc.org/sqlite FTS5 | **Yes** (v1.64.0) | `m0/fts5/fts5_test.go` |

Sync reliability, the paste route and the gate per founder are all **untested**. After the run, `go run ./m0/summarize` produces those tables from `m0-results/`.

## Gate (PRD section 17), per founder

| Person | Best route | Passes? |
|---|---|---|
| Tushar | untested | untested |
| Akshay | untested | untested |
| Akhil | untested | untested |

## PRD statements that turned out wrong

Items 1 to 12 are in `docs/M0-notes.md` under "PRD corrections", with sources. In short:

1. ChatGPT custom MCP servers are documented only for Business and Enterprise/Edu. "Developer mode" is no longer a step (§3, §4).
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
7. Codex project hooks need project trust and a manual review of each hook (§11.1).
8. SessionEnd timing budgets are 1.5 s for Claude Code and 1 to 3 s for Codex. Both fire on extra occasions (§11).
9. The Go version needed is 1.26, not 1.23 (README, AGENTS). Already fixed.
10. A bare `sk-` secret pattern matches ordinary words. Use anchored regexes (§10.3).
11. Two cited source URLs have moved (§4).
12. The "most common stumbling block" quote is not on any current Claude page (§9).

Found while building and testing:

13. **Cloudflare quick tunnels do not support SSE.** Any dev or test setup behind a quick tunnel must use stateless JSON responses. The stub does. Production behind a real domain is not affected.
14. **The PRD has no paste-route extraction prompt.** One is written in `docs/prompts/M0-extract.md` for M1 to reuse.
15. **"5 real chats" (PRD §17) conflicts with "no real research data in M0" (AGENTS.md).** The runbook uses the made-up chats from step 3 by default. Real chats are optional, and only counts are recorded.
16. **Claude Code's transcript already held the final reply at `Stop`**, and the payload also carries `last_assistant_message`. PRD §11.2's design holds, and `last_assistant_message` gives a cheap fallback.

## Recommendation

**Decision pending the founder run.** There is no gate evidence yet.

The planned decision depends on the result:

| If the founder run shows | Then |
|---|---|
| Route A in Claude passes 8/10 in under 30 s for all three | **Go** for M1, with route B as the ChatGPT route if ChatGPT can't write |
| It fails for anyone, and the paste route also fails for them | Follow PRD section 17 and evaluate route E before M1 |

Changes to the M1 plan, whatever the run shows:

1. **Auth:** add CIMD, keeping DCR as a fallback. Implement every item in correction 2. Test against Claude and ChatGPT before real data.
2. **Transport:** stateless Streamable HTTP with JSON responses is enough for the seven tools. Prefer it in M1, because it removes session state and works behind any proxy.
3. **Tools:** set all four annotations explicitly. Keep ignoring unknown arguments such as `author` instead of rejecting them, so a call isn't wasted.
4. **Route B moves up** if ChatGPT can't write. The paste box and its extraction prompt become the main ChatGPT route, not a fallback.
5. **Hooks:** `nomiso hook install` must print the Codex trust steps. `nomiso doctor` must detect untrusted or unreviewed hooks.
6. **Timing:** advise "Always allow" for `sync_research` in Claude once trust is established. In ChatGPT a confirmation click per chat can't be avoided.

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

- **Remove the probe hooks** (`.claude/settings.json` and `.codex/hooks.json`) in the same PR that closes M0. Otherwise every session in this repo keeps writing payload files to `m0-results/raw/`.
- Update the PRD to v0.3 with the corrections above before any M1 code, then merge.

## Limits of the sync test

The sync test is a best case. The chats are short and made up, with clean, structured content. Passing the gate is necessary, but it does not measure real capture coverage. That is measured in the trial (PRD §18).

## Untested, and why

- Everything that needs a signed-in founder account: rows 1–11, sync reliability, the paste route and the gate. Pending the runbook.
- Codex hook payloads. The project trust and hook review steps belong to a person. An agent-side per-run bypass was refused by policy.
- Interactive Claude Code `SessionEnd`, triggered by `/exit`, `/clear` or `/resume`.
