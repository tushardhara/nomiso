# Prompt: walk me through the M0 solo pilot

You are working in the `nomiso` repository on branch `m0-stub`. Read `AGENTS.md`, `docs/M0-runbook.md` and `m0/stub/README.md` first.

## Goal

Take me through runbook **step 0** only: the solo pilot. At the end I want to know whether it is worth booking the 1.5-hour session with Akshay and Akhil.

## How to work with me

- **One step at a time.** Give me one thing to do, then wait until I say "done" or paste what I see.
- **Tell me exactly what to type and where:** which terminal, which app, which button. Put commands in a code block I can copy.
- **Do everything you can yourself.** Run checks, read logs, fill in files. Only hand me the steps that need a person: typing passphrases, signing in, clicking in Claude, ChatGPT and Codex.
- **Never ask me to paste a passphrase or a token into this chat.** I type passphrases only into my own terminal with `read -rs`, and into the sign-in page.
- **After each step, check the evidence yourself.** Read `m0-results/raw/http.jsonl`, `oauth.jsonl` and `calls.jsonl`, and tell me in one line whether the step worked.
- **If something fails,** find the cause in the logs before asking me anything. If the stub is at fault, fix it on this branch, run `make check`, commit and push, then tell me what to restart and retry. If the provider refuses (for example my plan can't add a server), record the exact message and move on.
- Keep messages short and in plain words.

## The steps

1. **Check the setup.** Confirm Go, `cloudflared`, `claude` and `codex` are installed and that I am on `m0-stub` with the latest commit. Run `make check`.
2. **Codex hooks** (runbook 0.1). Guide me through trusting the project and the two hooks, one short session, and exit. Then read the probe output and record the stdin fields.
3. **Claude Code interactive exit** (runbook 0.2). Then record the `SessionEnd` reason.
4. **Start the tunnel and the stub** (runbook 0.3). Tell me what to run in terminal 1 and terminal 2. Check the metadata URL yourself once I give you the tunnel address.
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
