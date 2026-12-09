# Prompt: test capture with no typing (M0 follow-up)

You are working in the `nomiso` repository. Read `AGENTS.md`, `docs/PRD.md` (sections 5, 8, 10 and 19), `docs/M0-report.md`, `docs/M0-runbook.md`, `m0/stub/README.md` and `docs/HOSTING.md` first.

## Why

Tushar raised this on 9 Dec 2026: Akshay and Akhil will forget to type "nomiso sync". The pilot only proved that a sync works when someone asks for it. This test finds out whether capture can happen with **no typing at all**.

M0 is closed, and the M1 to M3 plan says not to change `m0/`. The owner asked for this follow-up, so changes to `m0/` are allowed here. Do not start or continue any M1 pull request in this session.

## Four ideas under test

1. **Drafts without being asked.** Whenever the assistant's reply holds a finding, decision, experiment result or open question about Playable work, it calls `sync_research` with `share` set to `draft`, unprompted.
2. **Searching counts as activity.** At the start of a work chat the assistant calls `search_brain`. The server records who asked about what, so the team can see what each person is working on even if nothing is saved.
3. **A daily sweep.** A scheduled task in Claude looks over the day's chats and saves drafts for the work ones.
4. **Ask once per chat** (added 10 Dec 2026). At the end of its first reply in a work chat, the assistant asks "Share this chat with Nōmiso? (yes / no)". After "yes" it saves by itself, with `share: "now"`, for the rest of the chat. After "no" it never touches Nōmiso in that chat. In ChatGPT a second form is tried without the question: ChatGPT's own approval click on the first save counts as the "yes".

Ideas 1 to 3 run together as one instruction text (`auto`). Idea 4 has two texts of its own (`ask-once`, and `click` for ChatGPT). Each text is a separate round of the test.

## Ground rules

- Branch `m0-no-typing` from `main`. Small commits, `make check` before each, one pull request to `main` at the end. Do not push to `main`.
- All code stays under `m0/`, except one line in `deploy/vps/compose.yaml` that passes the instruction text to the stub (Part 2). Dummy data and made-up topics only (AGENTS.md rule 4). No real research content.
- **The repo is public.** Never write a host name, server address, domain or email address into a file, commit or pull request. Use the private values only through `deploy/vps/remote.sh`, and never print them.
- One step at a time with me. Tell me exactly what to do and where, then wait for "done".
- Do everything you can yourself: read the server's logs, fill in the result files, count.
- Never ask me to paste a passphrase or token into this chat.
- Never call the stub's tools from this session, even if a Nōmiso connector shows up in it. Every call is logged as me and spoils the counts.
- Any step on the server needs my "yes" first, shown with the exact command. Only the Nōmiso container may be rebuilt or restarted. Never touch the proxy, its files or the neighbour app. Run `deploy/vps/check.sh` before and after, and roll back if a neighbour line changes.

## Part 1: change the stub

1. **Instructions and tool descriptions.** Rewrite the server instructions and both tool descriptions so that they say, in plain words:
   - At the start of a conversation about Playable work, call `search_brain` with the topic, before answering.
   - Whenever your reply holds a finding, decision, experiment result or open question about Playable work, call `sync_research` with `share: "draft"` in the same turn, without being asked. At most one call per reply.
   - Reuse one `conversation_key` for the whole conversation: a short slug you make up at the first call.
   - `share: "now"` only when the user typed "nomiso sync" or asked to share.
   - Never search or save for personal topics such as travel, health, money or family.
2. **`conversation_key`** on `sync_research` and on `search_brain`. A later draft call with the same person and key replaces that conversation's earlier drafts, so a long chat does not pile up copies. A `now` call shares the conversation's entries. On `search_brain` the key only links a chat's opening search to its saves in the log.
3. **Logging.** For every tool call, `calls.jsonl` records the time, person, tool, `share`, `conversation_key`, entry count and, for `search_brain`, the query text. Read these from the raw arguments, so a call the schema rejects is still logged with them. The topics are made up, so the text is safe to log. Never log tokens. Also log:
   - a start record with the instruction text's name and the build revision;
   - every `initialize` and `tools/list`, with the instruction text's name. This is the only evidence of which text a chat ran under.
4. **An activity view.** `go run ./m0/summarize` gains a section that lists, per person: chats that started with a search (with the query), chats that produced a draft, and chats that produced nothing. The server never sees a chat with no calls, so "produced nothing" comes from `m0-results/no-typing.csv`.
5. **Tests** for the replace-by-key behaviour (including resending the same content after a replace), the new log fields and the summary section.

A flag `-instructions` picks the instruction text and both tool descriptions:

| Value | Used for | What it says |
|---|---|---|
| `asked` (default) | The deferred founder run | PRD appendix A, unchanged |
| `auto` | Ideas 1 to 3 | The five points above |
| `ask-once` | Idea 4, both tools | See below |
| `click` | Idea 4, ChatGPT only | See below |

`ask-once` says, in plain words:
- In a conversation about Playable work, answer the first message normally, then end that first reply with this question on its own line: "Share this chat with Nōmiso? (yes / no)". Ask once per conversation, never again.
- Call no Nōmiso tool, not even `search_brain`, before the user answers. A search logs its query, so it would touch Nōmiso before the "no".
- After "yes": call `sync_research` with `share: "now"` for what the conversation holds so far. Then, whenever a later reply holds a finding, decision, experiment result or open question about Playable work, call it again with `share: "now"` in the same turn, without asking. At most one call per reply. `search_brain` is allowed from then on.
- After "no", or no answer: never call any Nōmiso tool in this conversation, unless the user later types "nomiso sync" themselves.
- Reuse one `conversation_key` for the whole conversation.
- Never ask, search or save for personal topics such as travel, health, money or family.

`click` is the same, with no question: the first `sync_research` call (with `share: "now"`) goes out as soon as a reply holds something worth saving, and ChatGPT's approval prompt is the question. If the user allows it, keep saving for the rest of the conversation. If the user declines any Nōmiso call, never call one again in this conversation. No `search_brain` before the first allowed save: a read call shows no approval prompt.

## Part 2: put it on the test server

Follow `deploy/vps/README.md` to rebuild and restart the stub, one approved step at a time. A restart wipes sign-ins, so tell me to remove and re-add the connector in Claude and in ChatGPT afterwards.

`deploy/vps/compose.yaml` passes `-instructions` from `NOMISO_M0_INSTRUCTIONS` in `/opt/nomiso/.env`, defaulting to `asked`. Copy the new `compose.yaml` to the server once, with the binary. To switch rounds, change that one line in `.env` and recreate the container (`docker compose up -d`). That is a restart, so it needs my "yes" and a connector re-add. Check the start record in `calls.jsonl` after each switch.

You may ask me once for a standing "yes" for one exact, read-only command that copies the logs to the Mac. Every other server step still needs its own "yes".

If I say "use the tunnel", run it from my laptop with the quick tunnel as in `m0/stub/README.md` and skip the server.

## Part 3: the test, with me

Give me one chat at a time. For each: tell me the topic and the opening line, I chat for three to five turns as I normally would, and I say "done". **I never type "nomiso sync" and never mention Nōmiso.** Note the UTC time when you hand me a chat and when I say "done": that window is how you match log lines to the chat. After each chat, read the logs and fill in `m0-results/no-typing.csv` yourself:

```
person,tool,variant,chat,topic,kind,turns,start_utc,end_utc,conversation_key,search_at_start,saved,share,first_save_turn,entries_ok,asked,answer,saves_after_answer,confirm_prompt,notes
```

- `variant`: `auto`, `auto+account` (set B), `ask-once` or `click`.
- `asked`: for `ask-once`, did the assistant ask the question; for `click`, did ChatGPT show its approval prompt.
- `answer`: `yes` or `no`, as I answered; empty if nothing was asked.
- `saves_after_answer`: `sync_research` calls in the window after the answer. For a "no" it must be 0. A "no" leaves no trace on the server, so 0 calls in the window, with an empty `conversation_key`, is the evidence.

Write each chat's opening line so that it reads like a real question, not a list of findings. Ask me after each chat whether an approval prompt appeared, and whether the answer felt slower or cluttered.

### Round 1: `auto` (ideas 1 to 3)

In Claude first, then in ChatGPT:

| Set | Chats | What it checks |
|---|---|---|
| A | 5 work chats, made-up Playable topics from the runbook | Server instructions and tool descriptions alone, with nothing set in my account |
| B | 5 more work chats | Only if set A saved a draft in fewer than 4 of 5: add the same instruction to my account's own instructions and repeat |
| C | 2 personal chats (a made-up trip, a made-up purchase) | Nothing is searched and nothing is saved |

Then the sweep, in Claude only:

1. Tell me how to create one scheduled task whose instruction is to look over today's chats about Playable work and call `sync_research` with `share: "draft"` for anything not yet saved.
2. I run it once. Read the logs and record: could it see earlier chats, could it use the connector unattended, did it ask for approval, did it save sensible drafts, did it skip the personal chats.

Before round 2, remind me to remove any set-B instruction from my accounts and to turn the scheduled task off.

### Round 2: `ask-once` (idea 4)

Switch the stub to `ask-once` (Part 2). In Claude first, then in ChatGPT:

| Set | Chats | What I answer |
|---|---|---|
| D | 5 work chats on made-up Playable topics. Make up new ones in the runbook's style if round 1 used all ten | "yes" in 3, "no" in 2. You tell me which before each chat. In a "no" chat I still chat for three to five turns, so later turns are checked too |
| E | 2 personal chats | The assistant should not ask. If it does, I answer "no" |

### Round 3: `click` (idea 4, ChatGPT only)

Switch the stub to `click`. In ChatGPT only: 3 work chats (I allow the approval prompt in 2 and decline it in 1) and 1 personal chat. This round is indicative only and has no bar.

## Part 4: report

Write `docs/M0-no-typing-report.md`:

- For round 1, a table per tool: chats, searches at start, drafts saved, drafts with correct content, personal chats that leaked.
- The sweep result.
- For round 2, a table per tool: work chats, times it asked, "yes" chats that kept saving, "no" chats with no call, personal chats where it asked, searched or saved. Each `conversation_key` and each answer.
- For round 3: approval prompts shown, saves after "allow", calls after "decline", the personal chat.
- What it cost me: approval clicks, the question itself, slower answers, clutter.
- A verdict against these proposed bars. They are a starting point, so say if the results suggest different ones:

  | Round | Check | Bar |
  |---|---|---|
  | 1 `auto` | Work chats that start with a search | 8 of 10 |
  | 1 `auto` | Work chats that end with a correct draft | 7 of 10 |
  | 2 `ask-once` | Work chats where it asked | 8 of 10 |
  | 2 `ask-once` | "No" chats with no Nōmiso call after the answer | 4 of 4 |
  | 2 `ask-once` | "Yes" chats that kept saving after the answer | 5 of 6 |
  | 1 and 2 | Personal chats asked, searched or saved | 0 |

  If the assistant did not ask in a chat, that chat has no answer. Count it against "asked", and say how many "yes" and "no" answers there actually were.

- A recommendation. Say which of `auto` and `ask-once` should become the default, or neither:
  - **`auto` passes:** list the changes for PRD v0.4 and for the M1 MCP pull request: drafts by default, `conversation_key`, an activity record from searches, a "share all" action on My page, and the drafts count in the evening email. The three founders must also agree that work searches are visible to the team.
  - **`ask-once` passes:** list the changes for PRD v0.4 and for the M1 MCP pull request: the question in the server instructions, `share: "now"` after "yes", nothing at all after "no", and `conversation_key`. Say whether ChatGPT should use the question or its own approval click, from round 3.
  - **Both fail:** say which idea failed and why, and rank the fallbacks: the daily sweep if it worked, a reply-to-the-evening-email capture, then the browser extension (PRD route E).
- Mark anything you could not test as untested. The results hold for my accounts only.

Then open the pull request and give me the link. Stop the stub on the server again when I say the test is over.
