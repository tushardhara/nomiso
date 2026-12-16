<img src="site/assets/mark.svg" width="64" height="64" alt="Nōmiso logo: a brain drawn in two halves">

# Nōmiso

Shared memory for teams using different AI assistants.

Your teammate finds something useful in Claude. You ask ChatGPT about it and get their finding, with their name on it. Nōmiso (also written Nomiso, from the Japanese 脳みそ, "brains") is the open-source server you run in between.

[Try the interactive demo](https://tushardhara.github.io/nomiso/) · [Quickstart](docs/quickstart.md) · [All docs](docs/index.md)

## How it works

1. Alice researches a sign-up problem in Claude.
2. Claude asks once: "Share this chat with Nōmiso?" She says yes, and Claude saves her findings.
3. Later, Bob asks ChatGPT: "Has anyone looked at our sign-up drop-off?"
4. ChatGPT searches Nōmiso and answers with Alice's findings, citing each one.

## Why we built it

We are a small team that researches in ChatGPT, Claude and coding agents. Our findings stayed in private chats, and we repeated each other's experiments.

We did not want another inbox or chat app, so Nōmiso works inside the assistants we already use.

## Install with an AI agent

Copy this prompt into Claude Code, Codex, Cursor or another coding agent:

```text
Install Nōmiso from https://github.com/tushardhara/nomiso on this computer
for a local trial. Follow docs/quickstart.md and the "Installing Nōmiso for
a user" rules in AGENTS.md. Do not overwrite an existing install or its data.
Ask me whether I want fictional demo data, and ask for the name and email
to use for the first admin. When it runs, check the health endpoint and
tell me how to sign in. Ask before exposing the server to the internet,
spending money, adding an AI provider key or changing system-wide settings.
```

## Install manually

You need Git and Docker with Compose 2.24 or newer.

```sh
git clone https://github.com/tushardhara/nomiso.git
cd nomiso
docker compose up -d --wait
docker compose exec nomisod nomisod admin bootstrap alex alex@example.com
```

The first start builds the image from source. A `denied` line before the build is expected. Use your own short name and email in the last command, then open <http://localhost:8080/signin>.

Your data does not leave your computer. Sign-in codes go to a local mailbox, not real email. The [quickstart](docs/quickstart.md) shows how to read them.

Want fictional demo data? Load it before the last command, as the quickstart shows. It refuses to load once anyone has been added.

## What you can ask

- "Has anyone already looked into this?"
- "What did the team work on this week?"
- "What did we decide about pricing?"
- "Prepare me for today's meeting."

## Works with

| Tool | How it connects |
|---|---|
| Claude, ChatGPT | A custom connector (MCP). Needs a public https address. ChatGPT allows this only on some plans ([connectors](docs/connectors.md)). |
| Claude Code, Codex | The `nomiso` CLI, in repositories you opt in. macOS and Linux. |
| Any other chat | Paste it on the web page. Needs an AI model. |

An AI model is optional. Search, team context and meeting briefs work without one. Add Anthropic, OpenAI, Gemini or a local Ollama model to file entries into topic threads and spot contradictions ([models](docs/models.md)).

## Privacy and control

- You host it. Your data is stored in one SQLite file on your server. It goes to an AI provider only if you add one.
- Nothing is shared without consent. The assistant asks first. The CLI only captures sessions in repositories you opt in.
- You can correct or withdraw your own entries at any time. A withdrawn entry leaves search and summaries at once.
- Everyone on the team can see everything shared. One installation is for one trusted team.
- Nōmiso sends no scheduled emails. Email is only for sign-in codes and invitations.

A free hosted version is being evaluated. It is not open to the public.

## Status

No release is tagged yet, so the install builds from source. The quality of answers from real AI models has not been measured yet. [Project status](docs/production-readiness.md) lists what is tested and what is not.

## Contributing and licence

Read [CONTRIBUTING.md](CONTRIBUTING.md) to get started. Report security problems as [SECURITY.md](SECURITY.md) describes.

Nōmiso is licensed under Apache 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
