# M0 stub server

A throwaway server for milestone M0. Nothing in `cmd/` or `internal/` imports it. It holds dummy data only, in memory, and loses everything when it restarts.

It provides:

- **MCP** over Streamable HTTP at `/mcp`, with two tools:
  - `sync_research` (write). It saves entries under the signed-in user and ignores any `author` argument.
  - `search_brain` (read-only).
- **OAuth 2.1** for Claude and ChatGPT, using the standard endpoints:
  - `/.well-known/oauth-protected-resource[/mcp]`
  - `/.well-known/oauth-authorization-server`
  - `/register` (dynamic client registration)
  - `/authorize` (login page)
  - `/token` (PKCE S256, refresh-token rotation)
- **Three test users**: `tushar`, `akshay` and `akhil`. Each passphrase comes from `NOMISO_M0_PASS_<NAME>` and must be at least 12 characters. A user whose variable is unset cannot sign in. The server refuses to start if no user is set.
- **Instruction texts** for the no-typing test (`docs/prompts/M0-no-typing.md`), picked with `-instructions`. Each sets the server instructions and both tool descriptions:
  - `asked` (default): PRD appendix A. Sync only when asked.
  - `auto`: search at the start of a work chat, save drafts unasked.
  - `ask-once`: ask "Share this chat with Nōmiso? (yes / no)" once; after "yes", save with `share: "now"`; after "no", call nothing.
  - `click`: as `ask-once` but with no question; ChatGPT's approval prompt is the question.
- **`conversation_key`** on both tools: a slug the assistant reuses for one chat. A draft call with a key replaces the caller's earlier drafts from that chat; a `now` call shares them.
- **Logs** in `m0-results/raw/`, which git ignores. Tokens, codes and passphrases are never logged.
  - `calls.jsonl`: one line per MCP tool call, with time, user, tool, instruction text, argument size and outcome, plus `share`, `conversation_key` and the entry count for `sync_research`, and the query for `search_brain` (made-up topics only). Entry text is never logged. Calls rejected for a bad or missing token are logged too. Also a `start` record with the instruction text and build revision, and one line per `initialize`, `server/discover` and `tools/list`.
  - `oauth.jsonl`: each registration (including its redirect URIs), each authorize, login and token step.
  - `http.jsonl`: every request, with path, status and query parameter names only.

## Run it with an HTTPS tunnel

Claude and ChatGPT need a public HTTPS URL on port 443. A Cloudflare quick tunnel provides one.

1. Install the tunnel tool once:

   ```sh
   brew install cloudflared
   ```

2. In terminal 1, start the tunnel and copy the `https://….trycloudflare.com` URL it prints:

   ```sh
   cloudflared tunnel --url http://localhost:8080
   ```

3. In terminal 2, at the repo root, set the passphrases without echoing them. The syntax is zsh's:

   ```sh
   read -rs 'NOMISO_M0_PASS_TUSHAR?tushar passphrase: ' && echo && export NOMISO_M0_PASS_TUSHAR
   read -rs 'NOMISO_M0_PASS_AKSHAY?akshay passphrase: ' && echo && export NOMISO_M0_PASS_AKSHAY
   read -rs 'NOMISO_M0_PASS_AKHIL?akhil passphrase: '  && echo && export NOMISO_M0_PASS_AKHIL
   ```

4. Start the stub with the tunnel URL:

   ```sh
   go run ./m0/stub -public-url https://YOUR-TUNNEL.trycloudflare.com
   ```

5. Check it from anywhere:

   ```sh
   curl https://YOUR-TUNNEL.trycloudflare.com/healthz
   curl https://YOUR-TUNNEL.trycloudflare.com/.well-known/oauth-protected-resource/mcp
   ```

   The second command must show `"resource":"https://YOUR-TUNNEL.trycloudflare.com/mcp"`.

6. The connector URL to give Claude and ChatGPT is `https://YOUR-TUNNEL.trycloudflare.com/mcp`.

## Things to know

**Restarting the tunnel**

- A restart gives a new random URL.
- Claude does not let you edit a connector's URL, so remove the connector and add it again.
- Keep the tunnel running for a whole test session.

**Restarting the stub**

- A restart forgets registered clients, tokens and synced entries.
- A connector may then show a sign-in error. Disconnect and connect it again, or remove and re-add it.

**If the tunnel returns 502**

- That means it cannot reach the stub.
- The stub listens on `127.0.0.1:8080`, so try `cloudflared tunnel --url http://127.0.0.1:8080`.

**No SSE**

- Cloudflare quick tunnels do not support Server-Sent Events.
- So the stub runs stateless. Every request gets a plain JSON reply, and `GET /mcp` returns 405.

**Security**

- `/mcp` needs a valid OAuth token.
- The SDK's localhost DNS-rebinding check is turned off, because the tunnel forwards the public `Host` header to `localhost`.
- Stop both processes when you finish testing.

**Flags**

| Flag | Default | Meaning |
|---|---|---|
| `-listen` | `127.0.0.1:8080` | Address to listen on |
| `-public-url` | `http://localhost:8080` | Issuer and resource base. Must be https unless it is localhost |
| `-results` | `m0-results/raw` | Where the log files go |
| `-instructions` | `asked` | Instruction text: `asked`, `auto`, `ask-once` or `click` |
