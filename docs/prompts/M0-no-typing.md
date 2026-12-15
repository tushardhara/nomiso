# Prompt: test capture with no typing (M0 follow-up)

You are working in the `nomiso` repository. Read `AGENTS.md`, `docs/PRD.md` (sections 5, 8, 10 and 19), `docs/archive/M0-report.md`, `docs/archive/M0-runbook.md`, `m0/stub/README.md` and `docs/HOSTING.md` first.

## Why

Tushar raised this on 9 Dec 2026: Akshay and Akhil will forget to type "nomiso sync". The pilot only proved that a sync works when someone asks for it. This test finds out whether capture can happen with **no typing at all**.

M0 is closed, and the M1 to M3 plan says not to change `m0/`. The owner asked for this follow-up, so changes to `m0/` are allowed here. Do not start or continue any M1 pull request in this session.

## Three ideas under test

1. **Drafts without being asked.** Whenever the assistant's reply holds a finding, decision, experiment result or open question about Playable work, it calls `sync_research` with `share` set to `draft`, unprompted.
2. **Searching counts as activity.** At the start of a work chat the assistant calls `search_brain`. The server records who asked about what, so the team can see what each person is working on even if nothing is saved.
3. **A daily sweep.** A scheduled task in Claude looks over the day's chats and saves drafts for the work ones.

## Ground rules

- Branch `m0-no-typing` from `main`. Small commits, `make check` before each, one pull request to `main` at the end. Do not push to `main`.
- All code stays under `m0/`. Dummy data and made-up topics only (AGENTS.md rule 4). No real research content.
- **The repo is public.** Never write a host name, server address, domain or email address into a file, commit or pull request. Use the private values only through `deploy/vps/remote.sh`, and never print them.
- One step at a time with me. Tell me exactly what to do and where, then wait for "done".
- Do everything you can yourself: read the server's logs, fill in the result files, count.
- Never ask me to paste a passphrase or token into this chat.
- Any step on the server needs my "yes" first, shown with the exact command. Only the Nōmiso container may be rebuilt or restarted. Never touch the proxy, its files or the neighbour app. Run `deploy/vps/check.sh` before and after, and roll back if a neighbour line changes.

## Part 1: change the stub

1. **Instructions and tool descriptions.** Rewrite the server instructions and both tool descriptions so that they say, in plain words:
   - At the start of a conversation about Playable work, call `search_brain` with the topic, before answering.
   - Whenever your reply holds a finding, decision, experiment result or open question about Playable work, call `sync_research` with `share: "draft"` in the same turn, without being asked. At most one call per reply.
   - Reuse one `conversation_key` for the whole conversation: a short slug you make up at the first call.
   - `share: "now"` only when the user typed "nomiso sync" or asked to share.
   - Never search or save for personal topics such as travel, health, money or family.
2. **`conversation_key`** on `sync_research`. A later draft call with the same person and key replaces that conversation's earlier drafts, so a long chat does not pile up copies. A `now` call shares the conversation's entries.
3. **Logging.** For every tool call, `calls.jsonl` records the time, person, tool, `share`, `conversation_key`, entry count and, for `search_brain`, the query text. The topics are made up, so the text is safe to log. Never log tokens.
4. **An activity view.** `go run ./m0/summarize` gains a section that lists, per person: chats that started with a search (with the query), chats that produced a draft, and chats that produced nothing.
5. **Tests** for the replace-by-key behaviour, the new log fields and the summary section.

Keep the old behaviour reachable with a flag (for example `-instructions asked`), so the deferred founder run can still use the original instructions.

## Part 2: put it on the test server

Follow `deploy/vps/README.md` to rebuild and restart the stub, one approved step at a time. A restart wipes sign-ins, so tell me to remove and re-add the connector in Claude and in ChatGPT afterwards.

If I say "use the tunnel", run it from my laptop with the quick tunnel as in `m0/stub/README.md` and skip the server.

## Part 3: the test, with me

Give me one chat at a time. For each: tell me the topic and the opening line, I chat for three to five turns as I normally would, and I say "done". **I never type "nomiso sync" and never mention Nōmiso.** After each chat, read the logs and fill in `m0-results/no-typing.csv` yourself:

```
person,tool,variant,chat,topic,kind,turns,search_at_start,draft_saved,draft_turn,entries_ok,confirm_prompt,notes
```

Run these, in Claude first and then in ChatGPT:

| Set | Chats | What it checks |
|---|---|---|
| A | 5 work chats, made-up Playable topics from the runbook | Server instructions and tool descriptions alone, with nothing set in my account |
| B | 5 more work chats | Only if set A saved a draft in fewer than 4 of 5: add the same instruction to my account's own instructions and repeat |
| C | 2 personal chats (a made-up trip, a made-up purchase) | Nothing is searched and nothing is saved |

Write each chat's opening line so that it reads like a real question, not a list of findings. Ask me after each chat whether an approval prompt appeared, and whether the answer felt slower or cluttered.

Then the sweep, in Claude only:

1. Tell me how to create one scheduled task whose instruction is to look over today's chats about Playable work and call `sync_research` with `share: "draft"` for anything not yet saved.
2. I run it once. Read the logs and record: could it see earlier chats, could it use the connector unattended, did it ask for approval, did it save sensible drafts, did it skip the personal chats.

## Part 4: report

Write `docs/M0-no-typing-report.md`:

- A table per tool: chats, searches at start, drafts saved, drafts with correct content, personal chats that leaked.
- The sweep result.
- What it cost me: approval clicks, slower answers, clutter.
- A verdict against these proposed bars. They are a starting point, so say if the results suggest different ones:

  | Check | Bar |
  |---|---|
  | Work chats that start with a search | 8 of 10 |
  | Work chats that end with a correct draft | 7 of 10 |
  | Personal chats searched or saved | 0 |

- A recommendation:
  - **Pass:** list the changes for PRD v0.4 and for the M1 MCP pull request: drafts by default, `conversation_key`, an activity record from searches, a "share all" action on My page, and the drafts count in the evening email. The three founders must also agree that work searches are visible to the team.
  - **Fail:** say which idea failed and why, and rank the fallbacks: the daily sweep if it worked, a reply-to-the-evening-email capture, then the browser extension (PRD route E).
- Mark anything you could not test as untested. The results hold for my accounts only.

Then open the pull request and give me the link. Stop the stub on the server again when I say the test is over.
