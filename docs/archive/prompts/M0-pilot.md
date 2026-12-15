# Prompt: walk me through the M0 solo pilot

You are working in the `nomiso` repository on branch `m0-stub`. Read `AGENTS.md`, `docs/archive/M0-runbook.md`, `docs/HOSTING.md`, `deploy/vps/README.md` and `m0/stub/README.md` first.

The stub is hosted on a fixed address (`docs/HOSTING.md`). The host's values are in `~/nomiso-private/` on my Mac, outside the repo. **This repo is public:** never write the address, the server or anything from `~/nomiso-private/` into a file, commit or PR. The quick tunnel is only the fallback.

**The whole pilot was done on 9 Dec 2026, on the hosted stub** (Claude, ChatGPT, Codex and Claude Code hooks; see `m0-results/checklist.md` and `docs/archive/M0-report.md`). Use this prompt again only to re-run it, for example after a stub restart or a new Codex version.

## Goal

Take me through runbook **step 0** only: the solo pilot. At the end I want to know whether it is worth booking the 1.5-hour session with Akshay and Akhil.

## How to work with me

- **One step at a time.** Give me one thing to do, then wait until I say "done" or paste what I see.
- **Tell me exactly what to type and where:** which terminal, which app, which button. Put commands in a code block I can copy.
- **Do everything you can yourself.** Run checks, read logs, fill in files. Only hand me the steps that need a person: typing passphrases, signing in, clicking in Claude, ChatGPT and Codex.
- **Never ask me to paste a passphrase or a token into this chat.** The hosted stub's passphrases are in `/opt/nomiso/nomiso.env` on the server, and I read them over `ssh` in my own terminal. I type them only into the sign-in page, and into my own terminal with `read -rs` for the tunnel fallback.
- **After each step, check the evidence yourself.** Read `http.jsonl`, `oauth.jsonl` and `calls.jsonl`, and tell me in one line whether the step worked. For the hosted stub they are in `/opt/nomiso/data/` on the server: use `remote` from `deploy/vps/remote.sh`. For the tunnel they are in `m0-results/raw/`.
- **If something fails,** find the cause in the logs before asking me anything. If the stub is at fault, fix it on this branch, run `make check`, commit and push, then tell me what to restart and retry. For the hosted stub, that means redeploying as in `deploy/vps/README.md` under "New stub version", which wipes its in-memory state. If the provider refuses (for example my plan can't add a server), record the exact message and move on.
- Keep messages short and in plain words.

## The steps

1. **Check the setup.** Confirm Go, `claude` and `codex` are installed, and `cloudflared` too, but only for the tunnel fallback. Check that I am on `m0-stub` with the latest commit, and run `make check`.
2. **Codex hooks** (runbook 0.1). Guide me through trusting the project and the two hooks, one short session, and exit. Then read the probe output and record the stdin fields.
3. **Claude Code interactive exit** (runbook 0.2). Then record the `SessionEnd` reason.
4. **Check the hosted stub is up** (runbook 0.3) and that its metadata URL answers. Use the quick tunnel only if the hosted stub is unavailable. In that case, tell me what to run in terminal 1 and terminal 2, and check the metadata URL yourself once I give you the tunnel address.
5. **My plans** (runbook 0.4). Ask me for my exact Claude plan and ChatGPT plan and write them into the checklist.
6. **Claude connector** (runbook step 1, me only). Then tell me from the logs how far the sign-in got.
7. **ChatGPT connector** (runbook step 2, me only). If my plan can't add a server, record the exact wording and skip to step 9.
8. **One "nomiso sync"** in Claude, and one in ChatGPT if step 7 worked, using topic 1 from the runbook. Confirm from `calls.jsonl` that the entry was saved under my name.
9. **Write up the pilot.** Fill in my section of `m0-results/checklist.md` and the matrix rows that now have evidence. Leave everything else marked untested.

## Finish

Give me a short summary:

- Claude sign-in: worked or not, and where it stopped.
- ChatGPT: could I add the server on my plan, and could it write?
- The one sync: seconds, and whether an approval prompt appeared.
- Was the connector already on in a new chat?
- Codex and Claude Code hooks: what they send.
- **Your recommendation:** book the session with Akshay and Akhil now, or fix something first.

Commit the updated checklist, matrix and report to `m0-stub` and push. Do not start the full founder run, and do not start M1.
