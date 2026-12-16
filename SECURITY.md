# Security policy

## Supported versions

No release has been tagged yet. Until there is one, only the `main` branch is supported. After the first release, security fixes go to the latest release and to `main`.

## Reporting a vulnerability

Please report vulnerabilities privately. Don't open a public issue, discussion or pull request.

Use GitHub's private vulnerability reporting for this repository:

1. Go to the repository's **Security** tab.
2. Open **Advisories**.
3. Choose **Report a vulnerability**.

You can also open the form directly at <https://github.com/tushardhara/nomiso/security/advisories/new>. Only the maintainers can see the report.

If the **Report a vulnerability** button is missing, private reporting is not turned on yet. Open an issue titled "Security contact request", with no details of the problem. A maintainer will reply with a private way to send it.

Include as much of this as you can:
- what the problem is and what an attacker could do with it;
- the commit or version affected;
- steps to reproduce it, or a proof of concept;
- any logs, with tokens, keys and personal data removed.

## What to expect

Nōmiso is maintained by a very small team, so responses are best effort. We will try to:
- acknowledge your report within a week;
- keep you updated while we investigate and fix it;
- publish a GitHub security advisory once a fix is available, crediting you if you would like that.

Please give us a reasonable time to fix the problem before you disclose it publicly.

## Scope

In scope: the code in this repository, especially these areas.

- **Authentication and authorization.** Sign-in by email (link and 6-digit code), web session cookies, the OAuth 2.1 server (`internal/oauth`: PKCE, client registration, token issue, refresh rotation, scopes), CLI tokens and `nomiso login`.
- **The MCP endpoint** (`/mcp`, `internal/mcpserver`) and the REST API (`/api/`). This includes tool calls that work without a valid token or scope.
- **Data isolation.** Ways to:
  - read team data without signing in;
  - read another person's drafts or withdrawn entries;
  - correct or delete another person's entry;
  - act as another person;
  - reach `nomisod admin` functions over the network. Admin is meant to be available only from the server's shell.
- **Capture redaction.** Credentials that the CLI (`nomiso flush`) sends to the summariser or the server unredacted, or that the server stores, when they match a pattern `internal/redact` is meant to catch.
- **Secrets in logs, errors or stored job errors.** Examples are API keys, tokens and sign-in codes.
- **The deployment files in `deploy/`,** where a default is unsafe.

Out of scope:
- vulnerabilities in services Nōmiso uses (AI providers, ChatGPT, Claude, mail providers, Cloudflare, GitHub). Please report those to the vendor;
- weaknesses in a particular installation that come from its own configuration and not from this repository's defaults;
- denial of service by sheer volume against a self-hosted instance;
- social engineering and physical attacks.

## Known limitations

These are design limits, not vulnerabilities. Reports that only restate them are out of scope, but ideas for improving them are welcome as issues.

- **Redaction is best-effort, not data loss prevention.** `internal/redact` matches the shapes of common credentials: API keys, tokens, private key blocks, passwords in assignments and URLs, and similar. It will miss secrets in unfamiliar formats, and it does not look for personal or confidential information at all. Don't rely on it as your only safeguard.
- **Nothing is private within a team.** By design, everything shared is visible to every member of that team, and anyone signed in can search it. Drafts are visible only to their author.
- **One instance serves one team.** There is no multi-tenant isolation between teams on one server.
- **Data leaves the server.** Shared entries and pasted chats are sent to the configured AI provider for background jobs, if one is set up. Emails go through the configured mailer, and backups go to the configured storage. [docs/architecture.md](docs/architecture.md#privacy-boundary) lists what is sent where.
- **Sign-in is only as strong as each person's email account.** Anyone who can read a member's email can sign in as that member.
