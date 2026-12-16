# Connect your assistant

Each teammate connects their own assistant to Nōmiso and signs in as themselves. Pick yours:

| You use | Go to |
|---|---|
| Claude (web, desktop or mobile app) | [Claude](#claude) |
| ChatGPT | [ChatGPT](#chatgpt) |
| Claude Code | [Claude Code](#claude-code) |
| Codex | [Codex](#codex) |
| Claude Code or Codex, saving sessions automatically | [The nomiso CLI](#the-nomiso-cli) |

Below, `<server>` is your install's address, such as `nomiso.example.com`.

Claude and ChatGPT connect from the internet. They need a public https address ([self-host.md](self-host.md)). They cannot reach `localhost`.

Menus in Claude and ChatGPT change often. So this page links to each vendor's own help page for the clicks. The links were checked on 15 Dec 2026.

## Sign in once first

1. Your admin invites you ([admin.md](admin.md)). The email links to `https://<server>/signin`.
2. Enter your email address. Nōmiso emails you a 6-digit code and a link.
3. Type the code on the page, or open the link in the same browser. You see **My page**.

Type the code only into the Nōmiso page, never into a chat. No assistant needs it.

## Claude

Add Nōmiso as a custom connector:

- URL: `https://<server>/mcp`
- Authentication: OAuth. Leave the client settings at their defaults.

How to add it: [Get started with custom connectors using remote MCP](https://support.claude.com/en/articles/11175166) and [Add a connector that isn't in the directory](https://claude.com/docs/connectors/custom/add-unlisted).

Then connect it. A Nōmiso page opens. Enter your email, then the new code, then press **Allow**.

Plans: custom connectors are listed for Free, Pro, Max, Ultra, Team and Enterprise. Free allows one custom connector. On Team and Enterprise, an Owner adds it for the organization.

## ChatGPT

Add Nōmiso as a custom MCP server:

- URL: `https://<server>/mcp`
- Authentication: OAuth.

How to add it: [Connecting custom MCP servers in ChatGPT](https://help.openai.com/en/articles/12584461-connecting-custom-mcp-servers-in-chatgpt) and [Connect a custom MCP server](https://developers.openai.com/api/docs/guides/custom-mcp-server).

Plans: the help page lists custom MCP servers for ChatGPT Business and Enterprise/Edu workspaces on the web. Admins may have to allow them. Check the page for your plan first.

The founding team connected ChatGPT in December 2026 through Developer mode (Settings, Apps & Connectors, Advanced settings). The help page checked on 15 Dec 2026 does not describe that path for other plans, so it may no longer be offered.

ChatGPT may ask you to confirm each save. Press **Confirm**.

## Claude Code

```sh
claude mcp add --transport http nomiso https://<server>/mcp
```

Then type `/mcp` in Claude Code to sign in. Source: [Connect Claude Code to tools via MCP](https://code.claude.com/docs/en/mcp).

This has not been tested against Nōmiso yet. To save Claude Code sessions automatically, use the CLI below instead of, or as well as, the connector.

## Codex

Add the server as [Model Context Protocol](https://learn.chatgpt.com/docs/extend/mcp?surface=cli) describes. Then sign in with `codex mcp login <server-name>`. This has not been tested against Nōmiso yet.

## The nomiso CLI

The CLI saves Claude Code and Codex sessions from repositories you opt in. It runs on macOS and Linux. It accepts an `http://localhost` address, so it can point at a server on your own computer. Sign-in from the CLI to a local server has not been tested end to end.

```sh
go install github.com/tushardhara/nomiso/cmd/nomiso@latest
nomiso login --server https://<server>
cd <project> && nomiso hook install --repo .
nomiso schedule install
nomiso doctor
```

Full guide: [cli.md](cli.md).

## Check that it works

Ask your assistant: "What has the team shared in Nōmiso this week?" It should call Nōmiso and answer from your team's entries. With a new install, the answer may be that nothing is shared yet.

## When the assistant saves

By default (`NOMISO_CAPTURE_MODE=ask`), in a work chat the assistant answers your first message. Then it asks once: "Share this chat with Nōmiso? (yes / no)".

- After yes, it saves by itself for the rest of that chat.
- After no, it leaves the chat alone.
- Typing "nomiso sync" in any chat saves it once.

With `asked`, the assistant saves only when you type "nomiso sync" or ask it to. A save can then be a draft, which only you see until you share it on My page.

## If something goes wrong

| Problem | What to do |
|---|---|
| No sign-in email | Check spam and wait a minute. Ask your admin whether mail is set up (`/admin` shows it). |
| "Your invitation to Nōmiso has expired" | Ask your admin to press **Invite again**. |
| The assistant says Nōmiso is not connected | Connect it again from the connector settings. |
| `nomiso: command not found` | Add `$(go env GOPATH)/bin` to your `PATH` and open a new terminal. |
| A CLI check fails | Run `nomiso doctor`. Each failing line says how to fix it. |

## The tools

These are the tools Nōmiso gives an assistant. Their texts are in [`internal/mcpserver/modes.go`](../internal/mcpserver/modes.go). They name your team as `NOMISO_ORG_NAME` says.

| Tool | What it does |
|---|---|
| `sync_research` | Saves 1 to 10 findings, hypotheses, experiment results, proposed decisions or open questions from the chat. The author is always the signed-in person. A decision stays a proposal until a teammate confirms it. With the same `conversation_key`, an entry already saved from that chat is not saved twice. The reply names each entry's thread (provisional until job `place` files it) and up to 3 related entries by teammates. |
| `search_brain` | Read only. Searches shared entries, newest first when the query is empty. Filters: `person`, `since`, `thread_id`, `kind`, `only`. |
| `get_thread` | Read only. One thread: objective, state, cited understanding, entries in time order, links (proposed or confirmed), open questions and contributors. |
| `get_team_context` | Read only. What the team is working on, per person: recent entries, threads touched and when their captures last arrived. Then open threads, insights, decisions and open questions. Filters: `person`, `days` (default 14, at most 60), `topic`. |
| `prepare_meeting` | Read only. A brief of what was shared since the previous meeting (`NOMISO_MEETINGS`), or the last 7 days, or `days` back (at most 31). It covers progress by person, decisions needed, contradictions, duplicate work, replaced findings, blocked threads and open questions, each citing entries. Built on request from the database, with no model. Nothing is emailed. |
| `correct_entry` | Corrects one of your own entries. `edit` fixes it in place and keeps its id. `supersede` saves a new entry that replaces the old one, which stays as history. |
| `delete_entry` | Withdraws one of your own entries. Its text is removed, it leaves search, and summaries, links and insights drop it. The id stays as a tombstone. |

Nobody can correct or withdraw someone else's entry. That includes admins.

## How sign-in works

Every client uses the same OAuth 2.1 server inside nomisod:

1. The client reads `https://<server>/.well-known/oauth-protected-resource/mcp`. That names the server as its authorization server.
2. The client identifies itself. Claude and ChatGPT use a client metadata document (CIMD) at their own URL. The CLI and other clients register at `/register` (dynamic client registration, DCR). Redirects go only to an allowlist: Claude's and ChatGPT's callback URLs, and loopback addresses for local clients.
3. It sends you to `/authorize` with PKCE (S256). Nōmiso shows its email sign-in, then asks you to allow the client.
4. The client exchanges the code at `/token` for an access token (1 hour) and a refresh token (30 days, replaced on every use). Both are bound to `https://<server>/mcp`. Nōmiso supports `offline_access`, which ChatGPT asks for.

The author of every save is the signed-in person. An assistant cannot choose it. When an admin disables a person, all their tokens are revoked at once. The server stores tokens only as hashes.

`nomiso login` opens your browser on the server's sign-in page. It waits on a random port of `127.0.0.1` for the result. The CLI keeps its tokens in the macOS Keychain, or on Linux in a file with mode 0600. Signing in over SSH, without a browser on the same computer, does not work yet.
