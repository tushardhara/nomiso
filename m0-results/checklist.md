# M0 manual test checklist

Fill this in while following `docs/archive/M0-runbook.md`. Write `yes`, `no`, `blocked`, or the exact message you saw. Put any screenshots in `screens/`.

Test date: 2026-12-09 (Tushar's pilot)

## Step 0 (Tushar)

| Item | Result |
|---|---|
| Codex: did `/hooks` list the two repo hooks (Stop, SessionEnd)? | not in the `m0-stub` worktree, even when trusted: Codex reads a linked worktree's hooks from the main checkout (on `main`, no `.codex/`). Yes in a plain clone of `m0-stub`. See `hooks.md` |
| Codex: did you trust them, and did the session run? | yes, in the plain clone. `Stop` fired at once with the transcript readable. `/exit` only disconnects ("Any running work continues"); `SessionEnd` (`reason: other`) fired under a minute after that |
| Claude Code: did you finish the interactive `/exit` session? | yes: `Stop`, then `SessionEnd` with `reason: prompt_input_exit`, transcript readable at both |
| Tunnel URL used (it is not secret, it changes every run) | not used: hosted stub (`docs/HOSTING.md`), address sent privately |

## Tushar

| Item | Result |
|---|---|
| Claude plan | Ultra |
| ChatGPT plan | Pro |
| Claude: did OAuth complete? | yes: registration, sign-in and token; after 1 h Claude renewed the pass by itself (`refresh_token`, no new sign-in) |
| Claude: were both tools listed? | yes: "Search Nōmiso" (read-only) and "Sync research to Nōmiso" (write/delete) |
| Claude: default permission for `sync_research` / `search_brain` | Needs approval / Needs approval |
| Claude: approval prompt before `sync_research`? | no. The chat was in Auto mode; the Permissions page says Auto mode may act without asking even for tools set to "Needs approval" ("Always ask" forces a prompt) |
| Claude: was the connector already on in a new chat, before you touched it? | yes |
| ChatGPT: could you add a custom MCP server? (exact message if not) | yes, on Pro: chatgpt.com/plugins, Add custom MCP server, created as a plugin |
| ChatGPT: did OAuth complete? | yes: registration (client name "ChatGPT"), sign-in and token as tushar. Token renewal not seen yet |
| ChatGPT: was `sync_research` usable as a write tool? | yes: one call, saved as tushar with status shared |
| ChatGPT: approval prompt before `sync_research`? | yes: "Allow ChatGPT to use Nomiso M0?" with Always allow, Deny, Allow once. Clicked Allow once |
| ChatGPT: was the plugin already active in a new chat, before you touched it? | |
| Earlier chats: Claude (could see them / synced them / what it said) | |
| Earlier chats: ChatGPT | |
| Phone: Claude app shows and uses the connector | |
| Phone: ChatGPT app shows and uses the connector | |

## Akshay

| Item | Result |
|---|---|
| Claude plan | |
| ChatGPT plan | |
| Claude: did OAuth complete? | |
| Claude: were both tools listed? | |
| Claude: default permission for `sync_research` / `search_brain` | |
| Claude: approval prompt before `sync_research`? | |
| Claude: was the connector already on in a new chat, before you touched it? | |
| ChatGPT: could you add a custom MCP server? (exact message if not) | |
| ChatGPT: did OAuth complete? | |
| ChatGPT: was `sync_research` usable as a write tool? | |
| ChatGPT: approval prompt before `sync_research`? | |
| ChatGPT: was the plugin already active in a new chat, before you touched it? | |
| Earlier chats: Claude | |
| Earlier chats: ChatGPT | |
| Phone: Claude app | |
| Phone: ChatGPT app | |

## Akhil

| Item | Result |
|---|---|
| Claude plan | |
| ChatGPT plan | |
| Claude: did OAuth complete? | |
| Claude: were both tools listed? | |
| Claude: default permission for `sync_research` / `search_brain` | |
| Claude: approval prompt before `sync_research`? | |
| Claude: was the connector already on in a new chat, before you touched it? | |
| ChatGPT: could you add a custom MCP server? (exact message if not) | |
| ChatGPT: did OAuth complete? | |
| ChatGPT: was `sync_research` usable as a write tool? | |
| ChatGPT: approval prompt before `sync_research`? | |
| ChatGPT: was the plugin already active in a new chat, before you touched it? | |
| Earlier chats: Claude | |
| Earlier chats: ChatGPT | |
| Phone: Claude app | |
| Phone: ChatGPT app | |
