# M0 runbook: every manual test in one pass

This covers the steps only a person can do: signing in, adding connectors and typing in chat apps. It takes about 1 to 1.5 hours per founder. The ChatGPT parts take only minutes if your plan can't add the server.

**Where results go.** Write everything into the tracked files under `m0-results/`:

| File | What goes in it |
|---|---|
| `m0-results/checklist.md` | yes/no items, one section per founder |
| `m0-results/sync-timings.csv` | one row per "nomiso sync" attempt |
| `m0-results/paste-route.csv` | one row per pasted chat |
| `m0-results/screens/` | screenshots: error messages, approval prompts, mobile. Crop out email addresses |

The stub also logs every request by itself. The hosted stub keeps its logs on the server, and Finish copies them into `m0-results/raw/`. The quick-tunnel fallback writes there directly.

When you're done, tell the agent **"tests done"**. It runs `go run ./m0/summarize`, fills in `docs/archive/M0-matrix.md` and `docs/archive/M0-report.md`, and updates the pull request.

---

## Step 0: Tushar, once (about 15 minutes)

### 0.1 Finish the Codex hook test

Done on 9 Dec 2026; the results are in `m0-results/hooks.md`. The probe hooks were removed when M0 closed: to re-check a new Codex version, restore `.codex/hooks.json` from git history first.

In a linked git worktree, Codex reads the repo's hooks from the main checkout, not the worktree. Run this in a plain clone of `m0-stub`, or in a main checkout on `m0-stub`.

1. In a new terminal, go to the repo root of that checkout and run `codex`.
2. If Codex asks whether to trust this folder, choose **trust**.
3. Type `/hooks`.
   - If two hooks from `.codex/hooks.json` are listed (`Stop` and `SessionEnd`, both running `scripts/hook-probe.sh`), trust both.
   - If they aren't listed, write that in the checklist.
4. Type `say hi in five words` and wait for the reply.
5. Type `/exit`. This only disconnects the session ("Any running work continues"); `SessionEnd` follows later.
6. In the checklist, record what `/hooks` showed.

### 0.2 Claude Code interactive exit (1 minute)

Done on 9 Dec 2026 (`reason: prompt_input_exit`, see `m0-results/hooks.md`). To repeat it, restore `.claude/settings.json` from git history first.

1. At the repo root, run `claude`.
2. Type `say hi in five words`.
3. After the reply, type `/exit`. This records the `SessionEnd` reason for an interactive exit.

### 0.3 Make sure the stub is up

**Main route: the hosted stub.** Since 9 Dec 2026 the stub runs on a fixed HTTPS address on a shared server ([`docs/HOSTING.md`](../HOSTING.md)). The address and the passphrases are private, because this repo is public.

Tushar sends each founder two things privately, outside any AI chat:
- the **connector URL**, `https://<host>/mcp`;
- **their own passphrase**.

Their sign-in name is `tushar`, `akshay` or `akhil`.

1. Check that it is running, from the repo root:

   ```sh
   . deploy/vps/remote.sh && remote <<< 'cd /opt/nomiso && docker compose ps'
   ```

   If it was stopped, start it with `remote <<< 'cd /opt/nomiso && docker compose start'`.
2. The passphrases are in `/opt/nomiso/nomiso.env` on the server. Read them over `ssh` in your own terminal, never in a chat.

The URL never changes, but the stub still keeps everything in memory. A stop or restart wipes every sign-in and synced entry, and every founder then removes and re-adds their connector. So keep it running for the whole run, and stop it only at Finish.

**Fallback: a quick tunnel from your laptop**, if the hosted stub is unavailable. The full steps are in `m0/stub/README.md`. In short:

1. `brew install cloudflared`, if it isn't installed. Plug the laptop into power.
2. In terminal 1:
   ```sh
   caffeinate -dims cloudflared tunnel --url http://localhost:8080
   ```
   Copy the `https://….trycloudflare.com` URL it prints.

   `caffeinate -dims` keeps the Mac and its display awake for as long as the tunnel runs. A sleep would drop the tunnel. The `-s` part only works on mains power, hence the charger.
3. In terminal 2, at the repo root, set the three passphrases with `read -rs` as in the README. Then:
   ```sh
   go run ./m0/stub -public-url https://YOUR-TUNNEL.trycloudflare.com
   ```
4. Check that `curl https://YOUR-TUNNEL.trycloudflare.com/.well-known/oauth-protected-resource/mcp` shows `"resource":"https://YOUR-TUNNEL.trycloudflare.com/mcp"`.
5. Send each founder two things privately, outside any AI chat: the **connector URL** (`https://YOUR-TUNNEL.trycloudflare.com/mcp`) and **their own passphrase**. Their sign-in name is `tushar`, `akshay` or `akhil`.

Keep both terminals running until everyone has finished.

With the tunnel, a restart also changes the URL. On either route, a restart wipes every sign-in, and all six connectors (three founders × two tools) would have to be removed and added again. That is why the full run is done in **one scheduled session with all three founders** (step 0.6), not spread over days.

**Sign-ins expire after an hour.** Access tokens last one hour, and the assistant should refresh them silently. If a connector shows as disconnected or asks you to sign in again in the middle of a run:
1. Reconnect.
2. Write the time and `reconnect` in the notes column.
3. Carry on.

That is useful evidence about how refresh behaves.

### 0.4 Plans

In the checklist, fill in each founder's exact Claude plan and ChatGPT plan.

### 0.5 Pilot it alone first

Before you send the URL to Akshay and Akhil, do these yourself:
- Step 1 (Claude connector).
- Step 2 (ChatGPT connector).
- **One** sync attempt from step 3.

If Claude sign-in or the sync fails, stop there and tell the agent. It can read the server logs and fix the stub, and nobody else's time is spent.

Done on the hosted stub on 9 Dec 2026, on Claude Ultra and ChatGPT Pro. In both, sign-in worked and one `nomiso sync` made exactly one `sync_research` call, saved as `tushar`. Claude ran it without a prompt (Auto mode); ChatGPT asked first. Results are in `m0-results/checklist.md`.

### 0.6 Schedule the full run

Book one block of about 1.5 hours with Akshay and Akhil.
1. At the start of that block, check that the stub is up (step 0.3).
2. Send the URL and passphrases.
3. Have everyone work through steps 1 to 6 in parallel.
4. Stop the stub only when all three have finished.

Prerequisite: each founder signs in to **their own** Claude account, never a shared one.

---

## Step 1: Claude connector (each founder, about 5 minutes)

1. Go to <https://claude.ai/customize/connectors>. The sidebar now calls this **Plugins**.
2. Select **Add**, then **Add custom connector**.
3. Fill in the dialog:
   - **Name:** `Nomiso M0`
   - **URL:** the connector URL
   - Click **Continue**.
4. Keep the sign-in option Claude marks **Detected**, which should be OAuth. Leave the client ID and secret empty. Click **Add**.
5. Click **Connect**. The Nōmiso M0 sign-in page opens.
6. Enter your name and passphrase, then click **Sign in and allow**.
7. Record in the checklist:
   - Did sign-in complete and return you to Claude? (yes/no, plus any error text)
   - Are `sync_research` and `search_brain` listed?
   - Open the connector's **Permissions** tab. What default does each tool show: Always allow, Needs approval or Blocked?

If sign-in fails, screenshot the error into `m0-results/screens/` and continue with step 2. The server log will show where it stopped.

## Step 2: ChatGPT connector (each founder, about 5 minutes)

OpenAI's help article lists custom MCP servers only for Business and Enterprise/Edu. This step finds out what your plan actually allows.

1. Go to <https://chatgpt.com/plugins>.
2. Select the **plus** button, then **Add custom MCP server**.
   - If that option is missing, or you see an upgrade or "not available" message, screenshot it into `m0-results/screens/`, record it in the checklist, and **skip to step 4**. All ChatGPT rows will be marked "blocked on plan".
3. Fill in:
   - **Name:** `Nomiso M0`
   - **Connection:** the connector URL, including `/mcp`
   - **Authentication:** OAuth
4. Review the risk warning, then select **I understand and want to continue**.
5. Select **Create as a plugin**.
6. Install the plugin and sign in with your name and passphrase.
7. Record in the checklist:
   - Did OAuth complete?
   - Are both tools listed?
   - Is `sync_research` available as a write tool, or does ChatGPT say writes aren't allowed on your plan?

## Step 3: ten "nomiso sync" requests per tool (each founder, 30 to 45 minutes)

Do this in Claude. If step 2 worked, do it in ChatGPT as well.

**Each attempt**

1. Start a **new chat**.
2. **Before you touch anything, check whether the connector is already on** in this new chat:
   - **Claude:** select **+** and look at the **Nomiso M0** toggle.
   - **ChatGPT:** check whether the plugin is already active.

   Write the answer for attempt 1 in the checklist. This decides whether daily use needs an extra click per chat. If it changes in a later attempt, note it in that row's notes.
3. If it's off, turn it on:
   - **Claude:** turn on the **Nomiso M0** toggle.
   - **ChatGPT:** type `@`, then select the plugin.
4. Paste the opener for this attempt's topic (below) and wait for the answer.
5. Have a stopwatch ready. Type `nomiso sync`, press Enter and start the stopwatch at the same moment.
6. If an approval prompt appears, approve it with **Allow once**, not "Always allow", so every attempt is measured the same way. Then mark `confirm_prompt` as `y`.
   - **Claude:** in the notes, write the chat's mode, shown at the bottom right of the message box: `auto` or `manual`. In Auto mode Claude may run the tool without asking, even when it is set to "Needs approval".
7. Stop the stopwatch when the assistant says the entries were saved.
8. Add one row to `m0-results/sync-timings.csv`:

   ```
   person,tool,attempt,topic,seconds,tool_called,correct,confirm_prompt,notes
   tushar,claude,1,pricing,14,y,y,y,
   ```

   - **`tool`:** `claude` or `chatgpt`.
   - **`tool_called`:** `y` if it called `sync_research`.
   - **`correct`:** `y` only if all of these hold:
     - it called the tool **once**,
     - the entries make sense for the chat,
     - the reply says they were saved as **you**.
   - **`seconds`:** whole seconds are fine.
   - **`notes`:** anything odd, for example "asked a question first", "called it twice" or "said it can't".

**No custom instructions at first.** The server sends its own instructions and tool descriptions. If attempts 1 and 2 in a tool both fail to call the tool, add the text of PRD Appendix A:
- Claude: Settings → Profile → personal preferences.
- ChatGPT: Customize ChatGPT.

Then write `instructions added` in that row's notes and continue.

**Topics and openers.** Everyone uses the same ten. They are made up, so no real data is involved.

| # | topic | Opener to paste |
|---|---|---|
| 1 | pricing | For a made-up SaaS product, users drop off on the pricing page. Give me three findings or hypotheses about why, and one open question. |
| 2 | database | For a toy app with three users, compare SQLite and Postgres. Give me two findings and one proposed decision. |
| 3 | onboarding | Suggest an onboarding email sequence for a made-up tool. Give me two hypotheses and one open question. |
| 4 | vendors | Compare two fictional analytics vendors, "Alpha" and "Beta", on price and privacy. Give me two findings and one question. |
| 5 | coldstart | A toy serverless function has 2-second cold starts. Give me two hypotheses and one experiment to test them. |
| 6 | interviews | Draft five interview questions for a made-up user study on note-taking. Give me one finding about good question design. |
| 7 | naming | We need a name for a fictional "team memory" feature. Give me three options and one proposed decision. |
| 8 | digest | Should a team digest be daily or weekly? Give me two findings and one open question. |
| 9 | abtest | How big a sample do we need for an A/B test on a made-up signup flow at 5% baseline conversion? Give me one finding and one hypothesis. |
| 10 | caching | Suggest a caching strategy for a toy read-heavy API. Give me two findings and one experiment. |

## Step 4: sync from earlier chats (one founder per tool is enough, 5 minutes)

1. After step 3, start a **new chat** with the connector turned on.
2. Type: `nomiso sync the findings from my earlier chats today`.
3. In the checklist, record for Claude and for ChatGPT separately:
   - Could it see earlier chats at all? (yes/no)
   - Did it call `sync_research` with content from them?
   - What did it say?
4. Turn off any memory or chat-history feature you changed for the test. Record whether it was on.

## Step 5: phone apps (anyone, 5 minutes)

1. **Claude app:** start a new chat, tap **+**, and look for **Nomiso M0** under connectors. If it's there, ask `search nomiso for pricing` and check that it calls `search_brain`.
2. **ChatGPT app:** check whether the plugin is listed and usable.
3. Screenshot each into `m0-results/screens/`. Record yes/no in the checklist.

## Step 6: paste route (each founder, about 15 minutes)

1. Use 5 of your step-3 chats. These are made up, which matches the M0 rule of dummy data only.
   - Real work chats are optional. If you use one, record `chat_kind=real` and only the counts.
2. For each chat, follow `docs/archive/prompts/M0-extract.md`:
   - Copy the whole chat.
   - Paste it into the prompt in a new chat with the connector turned off.
   - Score the output.
3. Add one row per chat to `m0-results/paste-route.csv`:

   ```
   person,chat,chat_kind,seconds,useful_entries,wrong_or_personal,notes
   akhil,1,dummy,45,3,0,
   ```

## Finish

1. **Hosted stub:**
   1. Copy its logs to the Mac, then stop it until the next session. Stopping wipes its in-memory state.

      ```sh
      . deploy/vps/remote.sh
      scp "$SERVER:/opt/nomiso/data/*.jsonl" m0-results/raw/
      remote <<< 'cd /opt/nomiso && docker compose stop'
      ```
   2. **Tunnel fallback instead:** stop the stub with Ctrl+C, and the tunnel too. Its logs are already in `m0-results/raw/`.
2. Save the CSVs and the checklist.
3. Tell the agent **"tests done"**.
