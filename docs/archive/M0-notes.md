# M0 notes: verify before coding

Checked 9 Dec 2026. Installed locally: Go 1.26.4, Claude Code 2.1.332, codex-cli 0.171.0.

Quotes are from the official pages, fetched on the check date. "Unconfirmed" means no official page says it and M0 has to test it.

## 1. Official Go MCP SDK

**Version**
- Module: `github.com/modelcontextprotocol/go-sdk`.
- Latest stable: **v1.9.1**, tagged 7 Dec 2026.
- Its `go.mod` needs Go 1.25.0.
- Sources: [release v1.9.1](https://github.com/modelcontextprotocol/go-sdk/releases/tag/v1.9.1), [go.mod](https://github.com/modelcontextprotocol/go-sdk/blob/v1.9.1/go.mod).

**Streamable HTTP**
- Signatures, confirmed with `go doc` against v1.9.1:
  - `mcp.NewServer(impl *Implementation, opts *ServerOptions) *Server`
  - `mcp.NewStreamableHTTPHandler(getServer func(*http.Request) *Server, opts *StreamableHTTPOptions) *StreamableHTTPHandler`
- Options:
  - `Stateless`: no `Mcp-Session-Id` header, and GET/DELETE return 405.
  - `JSONResponse`: replies as `application/json` instead of SSE.
  - `DisableLocalhostProtection`.
- Supported protocol versions: 2026-07-28, 2025-11-25, 2025-06-18, 2025-03-26, 2024-11-05.
- Sources: [pkg.go.dev mcp](https://pkg.go.dev/github.com/modelcontextprotocol/go-sdk@v1.9.1/mcp), [shared.go](https://github.com/modelcontextprotocol/go-sdk/blob/v1.9.1/mcp/shared.go).

**DNS-rebinding check: this affects the tunnel.**
- By default, a request that arrives on a loopback address with a non-loopback `Host` gets **403**, and that is exactly what `cloudflared` → `localhost:8080` produces.
- The M0 stub will set `DisableLocalhostProtection: true`. OAuth bearer auth protects `/mcp` instead.
- Source: [streamable.go](https://github.com/modelcontextprotocol/go-sdk/blob/v1.9.1/mcp/streamable.go).

**Declaring tools**
- Signature: `mcp.AddTool[In, Out any](s *Server, t *Tool, h ToolHandlerFor[In, Out])`.
- Handler: `func(ctx, *CallToolRequest, In) (*CallToolResult, Out, error)`.
- The input schema is inferred from the `In` struct:
  - The `jsonschema:"..."` tag becomes the description.
  - A field without `omitempty` is required.
  - Structs get `additionalProperties: false`, so an unexpected `author` argument would fail validation unless the schema is loosened.
  - Input is validated before the handler runs.
- A plain `error` returned by the handler becomes `isError: true` tool output.

**Annotations** (`mcp.ToolAnnotations`)

| Field | Type | Default when unset |
|---|---|---|
| `ReadOnlyHint` | `bool` | false |
| `DestructiveHint` | `*bool` | true |
| `IdempotentHint` | `bool` | false |
| `OpenWorldHint` | `*bool` | true |

Because the pointer fields default to true, both must be set explicitly.

**Auth helpers**
- Signatures:
  - `auth.RequireBearerToken(verifier TokenVerifier, opts *RequireBearerTokenOptions) func(http.Handler) http.Handler`
  - `TokenVerifier func(ctx, token string, req *http.Request) (*TokenInfo, error)`
- `TokenInfo{Scopes, Expiration, UserID, Extra}`. Inside a tool, read it from `req.Extra.TokenInfo`.
- Middleware responses:
  - Missing token, or a verifier error wrapping `auth.ErrInvalidToken`: **401** with `WWW-Authenticate: Bearer resource_metadata="…"`.
  - A zero `Expiration`: 401, unless `AllowMissingExpiration` is set.
  - Missing scope: 403.
- Metadata: `oauthex.ProtectedResourceMetadata` and `auth.ProtectedResourceMetadataHandler`.
- **There is no authorization server in the SDK**, only resource-server helpers and client flows. The M0 stub will have its own, written with the standard library.
- Sources: [auth.go](https://github.com/modelcontextprotocol/go-sdk/blob/v1.9.1/auth/auth.go), [docs/protocol.md](https://github.com/modelcontextprotocol/go-sdk/blob/v1.9.1/docs/protocol.md).

## 2. Claude custom connector: OAuth requirements

Sources:
- [AUTH](https://claude.com/docs/connectors/building/authentication)
- [TRB](https://claude.com/docs/connectors/building/troubleshooting)
- [ADD](https://claude.com/docs/connectors/custom/add-unlisted)
- [GS](https://claude.com/docs/connectors/getting-started)
- [SUP](https://support.claude.com/en/articles/11175166)

**Discovery**
- A `401` from the MCP URL with a `WWW-Authenticate` header that points to the metadata document is required. Claude does not honour that header on a `200`.
- Fallback probes: `/.well-known/oauth-protected-resource/<mcp-path>` first, then `/.well-known/oauth-protected-resource`.
- "the document's `resource` field must equal the URL as the user enters it in Claude, including any path component". So `resource` = `<public-url>/mcp`.
- Authorization server metadata: `/.well-known/oauth-authorization-server`, with fallback to `/.well-known/openid-configuration`. (AUTH, TRB)

**Registration**
- Claude supports DCR, CIMD, or a client you register yourself.
- It picks CIMD only if the metadata advertises `client_id_metadata_document_supported: true` together with `none` as an auth method. Otherwise it uses DCR. "DCR registers Claude as a public client." (AUTH)

**Callback**
- "register exactly this redirect URI: `https://claude.ai/api/mcp/auth_callback`". This one URI covers web, Desktop, mobile and Cowork.
- Claude Code uses a loopback redirect plus its own CIMD. (AUTH)

**Token endpoint**
- PKCE `S256` on every request. Advertise `code_challenge_methods_supported: ["S256"]`.
- RFC 8707 `resource` is sent on both the authorize and token requests.
- `/token` is called form-encoded.
- Claude refreshes on a 401, and proactively within 5 minutes of expiry.
- A dead refresh token must return `invalid_grant`.
- "Rotate refresh tokens for public-client connections." (AUTH, TRB)

**Plans**
- Free, Pro, Max, Ultra, Team and Enterprise can add custom connectors. "On the Free plan, you can add one custom connector."
- On Team and Enterprise, an **Owner adds the connector** for the organisation and **each member clicks Connect and signs in individually**, so per-person attribution still works. (ADD, SUP)
- "You can't change authentication settings after you add a connector … remove the connector and add it again." (ADD) A quick-tunnel URL changes on every restart, so every restart means re-adding the connector.

**Write confirmation**
- "Claude can ask for your approval before it uses one of the connector's tools. Select **Allow once** … or **Always allow**". Per-tool settings are Always allow, Needs approval and Blocked. (GS)
- The default for a tool without `readOnlyHint` is **not documented**. That is TEST, matrix row 3.

**Mobile**
- "A connected connector is available in your conversations on the web, desktop, and mobile." (GS) Still untested (row 4).

**Network**
- Must be public HTTPS on port 443 and reachable over IPv4. (SUP, TRB)

## 3. ChatGPT custom MCP servers

Sources:
- [A](https://developers.openai.com/api/docs/guides/custom-mcp-server). The old `…/guides/developer-mode` URL now redirects here.
- [B](https://help.openai.com/en/articles/12584461-connecting-custom-mcp-servers-in-chatgpt)
- [C](https://developers.openai.com/plugins/build/auth)
- [D](https://developers.openai.com/plugins/deploy/connect-chatgpt)

**Developer mode is gone as a step.** "You don't need to turn on Developer Mode first. Instead, review and acknowledge the risk warning for each server you add." (B) Servers are added at chatgpt.com/plugins → **Add custom MCP server** → **Create as a plugin**. (A, D)

**Plans**
- "Custom MCP server connections and full MCP support are available for ChatGPT **Business and Enterprise/Edu** customers on ChatGPT web." (B)
- On Business, "Only admins and owners can create and publish plugins for custom MCP servers". (B)
- The English help article does not mention Plus, Pro or Free at all.
- The developer guide says "ChatGPT supports both read and write tools from your server" and names no plan. (A)
- **Plus/Pro eligibility is unconfirmed.** It must be tested on the founders' real accounts.

**Auth**
- Supported: OAuth, no auth, or mixed. Static API-key headers are not supported. (A, C)

**OAuth requirements (C)**
- RFC 9728 protected-resource metadata. ChatGPT sends its `resource` value back as the `resource` parameter on both authorize and token requests.
- RFC 8414 metadata, or OIDC discovery.
- `code_challenge_methods_supported` "must include `S256`. MCP servers are unsupported when their authorization server metadata omits this field".
- Registration: CIMD is preferred, but DCR or a predefined client also work.
- Redirect URI:
  - The stable `https://chatgpt.com/connector_platform_oauth_redirect` is used only if the metadata has `authorization_response_iss_parameter_supported: true` **and** every authorization response, including errors, carries `iss`.
  - Otherwise it is `https://chatgpt.com/connector/oauth/{callback_id}`.
- Refresh: "If OAuth is configured without offline_access, ChatGPT may lose access after the original authorization expires". (B)

**Write confirmation**
- "Tools without this hint are treated as write actions." "Write actions by default require confirmation."
- The choice can be remembered "for a given tool for a conversation". "New conversations will prompt for confirmation again." (A)
- So every fresh-chat "nomiso sync" will show a confirmation, and that counts against the 30-second target.

**Sign-in prompt**
- "Triggering the tool-level OAuth flow requires both metadata (`securitySchemes` and the resource metadata document) **and** runtime errors that carry `_meta["mcp/www_authenticate"]`." (C)
- That rule is for tool-level, or mixed, auth. The stub uses whole-server OAuth: every request without a token gets a 401 with `resource_metadata`, which is the server-level path C also documents.
- C also says to "stick to per-tool declarations even if the entire server uses the same policy". So the stub declares `securitySchemes` on each tool, in `_meta`, because the Go SDK has no top-level field for it.

**Mobile**
- "Can I connect custom MCP servers on mobile? No - web only." (B)

**Transport**
- Streamable HTTP. `search`/`fetch` tools "are no longer required". (A, B)

**Tool changes**
- After changing tools, select **Refresh** on the plugin's page, then start a new chat. (D)

## 4. modernc.org/sqlite and FTS5

- Latest is v1.64.0 (1 Dec 2026), which needs **Go 1.26.0**. The last version that supports Go 1.23 is v1.38.0. Source: `go list -m -json modernc.org/sqlite@v1.64.0`.
- The [package docs](https://pkg.go.dev/modernc.org/sqlite@v1.64.0) don't say whether FTS5 is compiled in.
- The generated sources do: the header of `lib/sqlite_{darwin_arm64,linux_amd64,linux_arm64}.go` contains `-DSQLITE_ENABLE_FTS5`.
- **Proof:** `m0/fts5/fts5_test.go` checks that `sqlite_compileoption_used('ENABLE_FTS5') = 1`, creates an `fts5` table, and runs a ranked `MATCH ... ORDER BY bm25()`. It passes and runs in `make check`.

## 4b. Cloudflare quick tunnel

Source: [TryCloudflare](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/do-more-with-tunnels/trycloudflare/)

Limits that matter for M0:

- "Quick Tunnels do not support Server-Sent Events (SSE)."
- "Each Quick Tunnel supports up to 200 in-flight requests."
- "The hostname changes each time you create a Quick Tunnel."
- There is no uptime guarantee.

What the stub does about the SSE limit: it runs the SDK's `Stateless` and `JSONResponse` modes. Every POST gets a plain JSON reply, and `GET /mcp` returns 405, so nothing waits on a stream. The cost is that the server cannot push messages to the client, which M0 does not need.

## 5. Hooks (input for Part 3)

### Claude Code

Sources: [hooks](https://code.claude.com/docs/en/hooks), [settings](https://code.claude.com/docs/en/settings)

**Where hooks live**
- Project hooks go in `.claude/settings.json`, which is committed.
- `Stop` takes no matcher. `SessionEnd` can match on `reason`.
- Interactive sessions skip project hooks until the workspace trust dialog is accepted.

**Stdin fields**
- Common to all hooks: `session_id`, `transcript_path`, `cwd`, `hook_event_name`, `permission_mode`, and others.
- `Stop` adds `stop_hook_active`, `last_assistant_message`, `background_tasks` and `session_crons`.
- `SessionEnd` adds `reason`: `clear`, `resume`, `logout`, `prompt_input_exit` or `other`. It also fires on `/clear` and `/resume`.

**Timing and the transcript**
- `SessionEnd` hooks "share a 1.5-second budget". A per-hook timeout can raise that, up to 60 s.
- The transcript is "written asynchronously and may lag". At Stop, the final message may not be in it yet, so use `last_assistant_message`.

### Codex

Sources: [hooks](https://developers.openai.com/codex/hooks), which redirects to learn.chatgpt.com/docs/hooks, and [config reference](https://learn.chatgpt.com/docs/config-file/config-reference).

**Where hooks live**
- Project hooks go in `<repo>/.codex/hooks.json`, or inline `[hooks]` in `.codex/config.toml`.
- "loads hooks only from trusted project layers."
- **Per-hook review:** "Before a non-managed hook can run, Codex requires you to review and trust the exact hook definition … new or changed hooks are marked for review and skipped until trusted." This is done in `/hooks` in the CLI.
- "In a linked Git worktree, a project layer can read hooks from the corresponding directory in the main checkout." This repo is a linked worktree. Which file wins is **unconfirmed**.
- Hooks are on by default. `codex features list` shows `hooks stable true`.

**Events**
- `SessionEnd` exists. It runs on archive or delete, on a normal close, or after 30 minutes idle.
- `reason` is always `other`.
- Timeout: 1 s by default, 3 s maximum.

**Stdin fields**
- Common: `session_id`, `transcript_path` (string or null), `cwd`, `hook_event_name`, `model`.
- `Stop` adds `turn_id`, `stop_hook_active`, `last_assistant_message` and `permission_mode`.

**Output**
- `Stop` must print JSON or nothing to stdout. `scripts/hook-probe.sh` prints nothing, so it is safe.

## PRD corrections

| # | PRD says | Docs say now | Impact |
|---|---|---|---|
| 1 | §3, §4 rows 5–6: ChatGPT custom MCP via "developer mode"; on Plus/Pro the sources conflict | Developer mode is no longer a step. Custom MCP servers are documented **only for Business and Enterprise/Edu**, on web. On Business only admins and owners can create them. Plus/Pro are not mentioned (B) | **Route A for ChatGPT may be impossible on personal plans.** We need the founders' ChatGPT plans. If they are Plus/Pro, M0 tests whether adding a server works at all; if it doesn't, route B is the ChatGPT route |
| 2 | §9: metadata endpoints and DCR | Also needed: a 401 with `resource_metadata`; the path-suffixed `/.well-known/oauth-protected-resource/mcp`; `resource` = full MCP URL; refresh-token rotation; `iss` in every authorization response for ChatGPT's stable redirect; `offline_access` for ChatGPT refresh | Add these to the M1 auth spec. The M0 stub will implement all of them |
| 3 | §9: dynamic client registration | MCP spec 2026-07-28 deprecates DCR in favour of CIMD. ChatGPT prefers CIMD; Claude uses it when advertised | M1 should support CIMD, keeping DCR as a fallback. The M0 stub uses DCR only |
| 4 | §8: read tools carry `readOnlyHint` | Claude's directory rules say every tool must declare both `readOnlyHint` and `destructiveHint`. The Go SDK defaults `destructiveHint` to true when unset | Set both hints on every tool |
| 5 | §17 gate: under 30 seconds | ChatGPT asks for confirmation on every write in every new conversation, and "remember" lasts one conversation only | The timing must include the confirmation click |
| 6 | §3: individual Claude plans or a Team plan | Free allows only **one** custom connector. On Team, an Owner adds the connector and each member signs in on their own | Attribution works on both. A Free account cannot test anything else alongside |
| 7 | §11.1: `nomiso hook install` merges `.codex/hooks.json` | Codex runs project hooks only in trusted projects, and only after a person reviews each hook in `/hooks`. Any change needs another review | Hook install needs a manual trust step, which `nomiso doctor` should detect |
| 8 | §11: SessionEnd as a capture point | Claude Code: 1.5 s shared budget, also fires on `/clear` and `/resume`. Codex: 1 s default, 3 s max, also fires after 30 min idle, `reason` always `other` | Keep `nomiso capture` well under 1 s (the PRD's 100 ms target is fine). Expect extra SessionEnd events |
| 9 | README and AGENTS: Go 1.23+ | The SDK needs Go 1.25. modernc.org/sqlite v1.64.0 needs Go 1.26 | `go.mod` is now `go 1.26.0`. Update README and AGENTS |
| 10 | §10.3: patterns `sk-`, `password=` | A bare `sk-` substring matches ordinary words such as "risk-free" | Use anchored regexes |
| 11 | §4 sources | `…/guides/developer-mode` redirects to `…/guides/custom-mcp-server`. `developers.openai.com/codex/hooks` redirects to `learn.chatgpt.com/docs/hooks` | Update the links |
| 12 | §9: Claude docs call authentication "the most common stumbling block" | That wording is not on any current Claude page | Cosmetic |
