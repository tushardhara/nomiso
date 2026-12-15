# Connect Claude, ChatGPT and the CLI

Nōmiso is a remote MCP server at `https://<server>/mcp`. Each teammate connects their own assistant to it and signs in as themselves. Below, `<server>` is your installation's host name, such as `nomiso.example.com`. The server must be reachable over `https` from the internet for Claude and ChatGPT ([DEPLOY.md](DEPLOY.md)).

Menus in Claude and ChatGPT change. This page links to each vendor's own help page for the clicks, and says only what Nōmiso needs. The links were checked on 15 Dec 2026.

## Before you connect: sign in once

1. Your admin invites you ([admin.md](admin.md)). The invitation email links to `https://<server>/signin`.
2. Enter your email address. Nōmiso emails you a 6-digit code and a link.
3. Type the code on the page, or open the link in the same browser. You see **My page**.

Type the code only into the Nōmiso page, never into a chat. Nobody at Nōmiso, and no assistant, needs it.

## Claude (claude.ai, desktop and mobile apps)

Add Nōmiso as a **custom connector** with the URL `https://<server>/mcp` and OAuth sign-in. Leave the OAuth client settings at their defaults: Nōmiso accepts Claude's client metadata document (CIMD) and dynamic client registration (DCR).

- How to add it: [Get started with custom connectors using remote MCP](https://support.claude.com/en/articles/11175166) and [Add a connector that isn't in the directory](https://claude.com/docs/connectors/custom/add-unlisted).
- Plans: those pages list custom connectors on Free, Pro, Max, Ultra, Team and Enterprise plans. Free allows one custom connector. On Team and Enterprise an Owner adds it for the organization.

After you add it, connect it. A Nōmiso page opens: enter your email, then the new code, then **Allow**.

## Claude Code

```sh
claude mcp add --transport http nomiso https://<server>/mcp
```

Then type `/mcp` in Claude Code to sign in. Source: [Connect Claude Code to tools via MCP](https://code.claude.com/docs/en/mcp). Not yet tested against nomisod: Claude Code as an MCP client. Its sign-in redirect is a loopback address, which nomisod allows. To capture Claude Code sessions automatically, use the `nomiso` CLI below instead of, or as well as, the connector.

## ChatGPT

Add Nōmiso as a **custom MCP server** with the URL `https://<server>/mcp` and OAuth authentication. Nōmiso supports refresh tokens and `offline_access`, which ChatGPT asks for.

- How to add it: [Connecting custom MCP servers in ChatGPT](https://help.openai.com/en/articles/12584461-connecting-custom-mcp-servers-in-chatgpt) and [Connect a custom MCP server](https://developers.openai.com/api/docs/guides/custom-mcp-server).
- Plans: the help page lists custom MCP servers for ChatGPT Business and Enterprise/Edu workspaces on the web, and admins may have to allow them. Check the page for your plan before you rely on it.
- The founding team connected ChatGPT in December 2026 through **Developer mode** (Settings, Apps & Connectors, Advanced settings). The help page checked on 15 Dec 2026 does not describe that path for other plans, so it may no longer be offered.
- ChatGPT may ask you to confirm each save. Click **Confirm**.

## Codex

Add the server as described in [Model Context Protocol](https://learn.chatgpt.com/docs/extend/mcp?surface=cli) (the old `developers.openai.com/codex/mcp` link redirects there), then sign in with `codex mcp login <server-name>`. Not yet tested against nomisod.

## The `nomiso` CLI (Claude Code and Codex sessions)

The CLI captures sessions from repositories you opt in, summarises them on your computer and uploads the entries. Setup and supported systems: [cli.md](cli.md).

```sh
go install github.com/tushardhara/nomiso/cmd/nomiso@latest
nomiso login --server https://<server>
cd <project> && nomiso hook install --repo .
nomiso schedule install
nomiso doctor
```

`nomiso login` opens your browser on the server's sign-in page and waits on a random port of `127.0.0.1` for the result. Sign in with your email and code, as above. The CLI stores its tokens in the macOS Keychain, or in a file with mode 0600 on Linux. Signing in over SSH, without a browser on the same computer, does not work yet.

## How sign-in works

Every client uses the same OAuth 2.1 server inside nomisod:

1. The client reads `https://<server>/.well-known/oauth-protected-resource/mcp`, which names the server as its authorization server.
2. It identifies itself: by a client metadata document at its own URL (Claude, ChatGPT), or by registering at `/register` (the CLI, and clients without a metadata document). Redirects go only to an allowlist: Claude's and ChatGPT's callback URLs, and loopback addresses for local clients.
3. It sends you to `/authorize` with PKCE (S256). Nōmiso shows its email sign-in, then asks you to allow the client.
4. The client exchanges the code at `/token` for an access token (1 hour) and a refresh token (30 days, replaced on every use). Both are bound to `https://<server>/mcp`.

The identity on every save is the signed-in person. An assistant cannot choose the author. An admin who disables a person revokes all their tokens at once. Tokens are stored only as hashes on the server.

## The tools

What each MCP tool does. The texts assistants see are in [`internal/mcpserver/modes.go`](../internal/mcpserver/modes.go); they name your team as `NOMISO_ORG_NAME` says ([configuration.md](configuration.md)).

| Tool | Changes data | What it does |
|---|---|---|
| `sync_research` | yes | Saves 1 to 10 findings, hypotheses, experiment results, proposed decisions or open questions from the chat. The author is the signed-in person. A decision is stored as a proposal until a teammate confirms it. With the same `conversation_key`, an entry already saved from that chat is not saved twice. The result names each entry's thread (provisional until job `place` files it) and up to 3 related entries by teammates |
| `search_brain` | no | Searches shared entries, newest first when the query is empty. Filters: `person`, `since`, `thread_id`, `kind`, `only` |
| `get_thread` | no | Reads one thread: objective, state, cited understanding, entries in time order, links (proposed or confirmed), open questions and contributors |
| `get_team_context` | no | What the team is working on: per person, recent entries, threads touched and when their captures last arrived; then open threads, insights, decisions and open questions. Filters: `person`, `days` (default 14, at most 60), `topic` |
| `prepare_meeting` | no | A brief of what was shared since the previous meeting (`NOMISO_MEETINGS`), or the last 7 days, or `days` back (at most 31): progress by person, decisions needed, contradictions, duplicate work, replaced findings, blocked threads and open questions, each citing entries. Built on request from the database, with no model. Nothing is emailed |
| `correct_entry` | yes | Corrects one of the signed-in person's own entries. `edit` fixes it in place and keeps its id; `supersede` saves a new entry that replaces the old one, which stays as history |
| `delete_entry` | yes | Withdraws one of the signed-in person's own entries. Its text is removed, it leaves search, and summaries, links and insights drop it. The id stays as a tombstone |

Nobody can correct or withdraw someone else's entry, admins included.

**Capture mode.** With `NOMISO_CAPTURE_MODE=ask` (the default), in a work chat the assistant answers your first message, then asks once: "Share this chat with Nōmiso? (yes / no)". After yes it saves by itself for the rest of that chat; after no it leaves the chat alone. Typing "nomiso sync" in any chat saves it once. With `asked`, the assistant saves only when you type "nomiso sync" or ask; `sync_research` then takes `share` (`now` or `draft`), and a draft is visible only to you until you share it on My page.

## If something goes wrong

| Problem | What to do |
|---|---|
| No sign-in email | Check spam and wait a minute. Ask your admin whether mail is configured (`/admin` shows it) |
| "Your invitation to Nōmiso has expired" | Ask your admin to press **Invite again** |
| The assistant says Nōmiso is not connected | Connect it again from the connector settings |
| `nomiso: command not found` | Add `$(go env GOPATH)/bin` to your `PATH` and open a new terminal |
| A CLI check fails | Run `nomiso doctor`; each failing line says how to fix it |
