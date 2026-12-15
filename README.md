<img src="site/assets/mark.svg" width="64" height="64" alt="Nōmiso mark: two brain hemispheres">

# Nōmiso

What one of you learns in an AI chat, the whole team keeps.

Nōmiso (脳みそ, "brains") is a shared research memory for a small team, three founders. Everyone researches with AI: Claude, ChatGPT, Claude Code and Codex. Nōmiso keeps what each person found in one place, so the whole team can see:
- what everyone is working on;
- what the team has learned, topic by topic;
- where two people overlap or disagree.

In this team nothing is private. What you share, every teammate can search.

The landing page is in [`site/`](site/). Open `site/index.html` in a browser to see it.

### Why the name

脳みそ is everyday Japanese for brains. We pictured one brain that a whole team shares: each person researches on their own, and what they learn comes back to the same place for everyone else. Nōmiso is that brain for three founders and their AI tools.

## How it works

| Where you work | How it reaches Nōmiso |
|---|---|
| Claude or ChatGPT chat | The Nōmiso connector. Once per chat the assistant asks "Share this chat with Nōmiso?" If you say yes, the findings are saved. |
| Claude Code or Codex | The `nomiso` CLI. A hook records the session, and every 15 minutes the session is summarised on your Mac and uploaded. Secrets are removed before anything leaves your Mac. |
| Anything else | Paste the chat into the web page, then pick what to share. |

The server, `nomisod`, then does the rest:
- **Files each finding into a research thread.** A thread is a topic.
- **Keeps a summary for every thread.** Every sentence in it points back to the findings it came from.
- **Looks across people every night.** It flags contradictions, duplicate work and findings that a newer one replaced.
- **Prepares meetings on request.** Ask your assistant to prepare you: it gets a brief of what the team shared since the last meeting, every point cited. Nōmiso sends no digest or meeting emails; email is only for sign-in.

You can ask your assistant things like "what is the team's view on X?", "what is my teammate working on?" or "prepare me for today's meeting".

## Get started (each teammate)

You don't need to be technical. Your admin sends you the server address, for example `https://nomiso.example.com`. Below it is written as `https://<server>`.

### The easy way: let Claude or Codex walk you through it

Open Claude (claude.ai or the app), Claude Code or Codex, and paste this:

```
Help me set up Nōmiso. Read the setup guide here and follow it with me:
https://raw.githubusercontent.com/tushardhara/nomiso/main/README.md
(the section "Setup guide"). My server address is: <paste the address you were sent>
I'm not technical. Go one step at a time and tell me exactly what to click or type.
```

### Setup guide

**For AI assistants helping someone with this guide:**
- Go one step at a time and wait until the person says it worked.
- Never ask for their sign-in code, password or any key. They type the 6-digit code only into the Nōmiso web page, never into the chat.
- Menus may look a little different from what is written here. If so, ask for a screenshot.
- Which parts to do:
  - If they only chat in Claude, do steps 1, 2 and 5.
  - Add step 3 if they use ChatGPT.
  - Add step 4 if they use Claude Code or Codex. In Claude Code or Codex you may run step 4's commands yourself, after asking.

**Step 1. Sign in once on the website**
1. Open `https://<server>/signin`.
2. Type your email and press the button.
3. Open the email from Nōmiso. Check Spam if it isn't there.
4. Type the 6-digit code on the page, or click the link in the email using the same browser.
5. You see **My page**. You're in.

**Step 2. Connect Claude**
1. In Claude, click your name (bottom left), then **Settings**, then **Connectors**.
2. Click **Add custom connector**. Enter the name `Nōmiso` and the URL `https://<server>/mcp`, then click **Add**.
3. Click **Connect** next to Nōmiso. A Nōmiso page opens: type your email, then the new 6-digit code, then click **Allow**.
4. Nōmiso now shows as connected.

If **Add custom connector** is missing, your Claude plan may not allow custom connectors. Ask your admin.

**Step 3. Connect ChatGPT (optional)**
1. In ChatGPT, go to **Settings**, then **Apps & Connectors**, then **Advanced settings**, and turn on **Developer mode**.
2. Go back and click **Create**:
   - Name: `Nōmiso`
   - MCP server URL: `https://<server>/mcp`
   - Authentication: **OAuth**
3. Tick the box that says you trust the app, then click **Create**.
4. Sign in on the Nōmiso page the same way: email, then code, then **Allow**.
5. In a chat, turn Nōmiso on from the **+** menu. ChatGPT asks you to approve each save, so click **Confirm**.

**Step 4. Claude Code or Codex on a Mac (optional)**

This sends your coding sessions to Nōmiso. The summary is written on your own Mac by Claude Code, so Claude Code must be installed. Run these one at a time in **Terminal**:

On Linux, steps 3 to 8 are the same. Install Go from your package manager or from go.dev instead of Homebrew. In step 3, use `~/.bashrc` instead of `~/.zshrc` if your shell is bash. [docs/cli.md](docs/cli.md) lists what differs, and says what is not supported (Windows).

1. Install Homebrew if you don't have it yet. Check with `brew --version`. If that says "command not found", follow the one-line install at https://brew.sh.
2. Install Go:
   ```sh
   brew install go
   ```
3. Install the `nomiso` command and make it findable:
   ```sh
   go install github.com/tushardhara/nomiso/cmd/nomiso@latest
   echo 'export PATH="$PATH:$(go env GOPATH)/bin"' >> ~/.zshrc && source ~/.zshrc
   ```
4. Sign in:
   ```sh
   nomiso login --server https://<server>
   ```
   A browser page opens. Enter your email, then the code.
5. Opt in each project folder you want shared, and only those:
   ```sh
   cd <your project folder>
   nomiso hook install --repo .
   ```
6. Upload every 15 minutes, automatically:
   ```sh
   nomiso schedule install
   ```
7. Approve the new hooks once:
   - In Claude Code, type `/hooks` and approve them.
   - In Codex, type `/hooks` and trust them.
8. Check everything:
   ```sh
   nomiso doctor
   ```
   Every line should be OK. If a line says FAIL, it also says how to fix it.

**Step 5. Check that it works**
1. Start a new chat in Claude about something work-related.
2. At the end of its first reply, Claude asks **"Share this chat with Nōmiso?"** Say **yes**.
3. Open `https://<server>`. What Claude saved appears on **My page**.

**If something goes wrong**

| Problem | Fix |
|---|---|
| No sign-in email | Check Spam, wait a minute, try again |
| "This site can't be reached" | Check the address. On a Mac, if it worked for others, run `sudo dscacheutil -flushcache; sudo killall -HUP mDNSResponder` |
| Claude says Nōmiso isn't connected | Settings → Connectors → **Connect** again |
| `nomiso: command not found` | Run the `echo 'export PATH=…'` line from step 4.3 again, then open a new Terminal |
| Anything else | Send your admin a screenshot |

### Every day

- **Chat as usual.** Claude asks once per chat whether to share it. Say yes for work chats and no for personal ones.
- **Ask Claude:**
  - "What does Nōmiso say about pricing?"
  - "What is my teammate working on?"
  - "Prepare me for today's meeting."
- **Email:** only sign-in codes. There is no digest; ask for a meeting brief instead.
- **Pause:** run `nomiso pause --for 2h` to stop capturing coding sessions for two hours, and `nomiso resume` to start again.
- **Take something back:** on **My page**, click **Withdraw** next to the item. It disappears from search, from thread summaries and from meeting briefs.

## Run the server (admin)

`nomisod` is one Go program with one SQLite file.

To try it on your own machine with nothing but Docker (no domain, email service or API key), see [docs/quickstart.md](docs/quickstart.md): `docker compose up -d` from a clone.

The team's live install is backed up continuously to Cloudflare R2.

It needs:
- a host with Docker;
- Resend for email;
- a Claude API key for the background jobs;
- an R2 bucket.

The full runbooks:
- [docs/DEPLOY.md](docs/DEPLOY.md): install behind Caddy and Cloudflare, step by step.
- [docs/BACKUP.md](docs/BACKUP.md): backups, health checks and how to restore.

Add the first admin (there is no sign-up page), then invite the team from `/admin`:
```sh
docker compose exec nomisod nomisod admin bootstrap <name> <email>
```
[docs/admin.md](docs/admin.md) covers invitations, roles and disabling people.

Several teams on one machine, each in its own container: [docs/cloud.md](docs/cloud.md) (supervised, for internal validation only; no public signup).

## Develop

Requires Go 1.26 or newer (`brew install go`).

```sh
make check        # vet, test, build: must pass before every commit
make run          # start nomisod on :8080
```

Read [AGENTS.md](AGENTS.md) before changing code, and [docs/PRD.md](docs/PRD.md) for what the product must do.

```
cmd/nomisod/        the server
cmd/nomiso/         the CLI
internal/           everything else: store, sign-in, OAuth, MCP tools, jobs, web pages
Dockerfile, compose.yaml, env.example
                    the standalone install (docs/quickstart.md)
deploy/nomisod/     Docker image, Compose file and Caddy block for the live install
deploy/litestream/  backup config
deploy/cloud/       supervised cloud workspaces on one host (docs/cloud.md)
site/               the landing page: static HTML, CSS and JS, no build step
docs/               product spec, runbooks, test results
m0/, m0-results/    the first feasibility milestone (old, not used by the server)
```

## Status

- **Built:** milestones M1 to M3, in use by the team since 10 Dec 2026.
- **Tested:**
  - the unit tests;
  - an offline end-to-end check on a practice dataset;
  - a search benchmark.
- **Not done yet:**
  - **The live check of the AI jobs with real models** ([docs/M3-eval.md](docs/M3-eval.md)).
  - **A decision on embeddings:** search scored 76% on the benchmark, below the 80% target ([docs/M2-benchmark.md](docs/M2-benchmark.md)).
  - **The founders' first week of real use.**

## Documents

| File | What it is |
|---|---|
| [docs/PRD.md](docs/PRD.md) | What the product must do. The source of truth |
| [docs/DEPLOY.md](docs/DEPLOY.md) | Installing the server |
| [docs/BACKUP.md](docs/BACKUP.md) | Backups and restore |
| [docs/backup-restore.md](docs/backup-restore.md) | Local backup and restore with `nomisod admin`; the restore-failed marker |
| [docs/export-format.md](docs/export-format.md) | Team and personal export, and import |
| [docs/M3-eval.md](docs/M3-eval.md) | End-to-end checks, and how to run the live one |
| [docs/M2-benchmark.md](docs/M2-benchmark.md) | Search benchmark and the embeddings question |
| [docs/M1-notes.md](docs/M1-notes.md) | Notes on the outside services we rely on, with sources |
| [docs/prompts/M1-M3.md](docs/prompts/M1-M3.md) | The build plan and its status |
| [docs/M0-report.md](docs/M0-report.md) | Results of the first feasibility milestone |
