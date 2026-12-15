# M1 doc checks

Checked 9 Dec 2026. Every source was fetched on that date.

How to read the quotes:
- Text in "double quotes" is verbatim from the page.
- Text without quotes is a paraphrase, marked "(para)" where the fetch tool summarised the page rather than returning it raw.
- "Not documented" means no official page I checked says it.
- "Inference" marks a conclusion of mine, not a statement from a source.

Already covered in `docs/archive/M0-notes.md` and not repeated here: Claude discovery rules, plans, and network rules; ChatGPT plan eligibility, mobile and write confirmation.

---

## 1. MCP authorization spec: CIMD on the authorization server

**Version**
- The latest spec is **2026-07-28**. `/specification/latest/basic/authorization` links to the 2026-07-28 pages.
- The spec pins **draft-ietf-oauth-client-id-metadata-document-00** (8 Oct 2025) as normative.
- The newest draft is **-03** (2 Nov 2026), an active OAuth WG document. The -03 differences are listed separately below.
- Sources:
  - https://modelcontextprotocol.io/specification/latest/basic/authorization
  - https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization/client-registration
  - https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization/security-considerations
  - https://datatracker.ietf.org/doc/draft-ietf-oauth-client-id-metadata-document/
  - -00: https://www.ietf.org/archive/id/draft-ietf-oauth-client-id-metadata-document-00.txt
  - -03: https://www.ietf.org/archive/id/draft-ietf-oauth-client-id-metadata-document-03.txt

**Status of CIMD and DCR (spec overview)**
- CIMD: "Authorization servers and MCP clients **SHOULD** support OAuth Client ID Metadata Documents".
- DCR: "Authorization servers and MCP clients **MAY** support the OAuth 2.0 Dynamic Client Registration Protocol … Dynamic Client Registration is deprecated and retained for backwards compatibility with authorization servers that do not support Client ID Metadata Documents."
- Deprecation box (client-registration page): "Dynamic Client Registration is deprecated as of protocol version `2026-07-28` (PR #2858) … it remains in the specification for at least twelve months after that revision's release before it becomes eligible for removal. New implementations should use Client ID Metadata Documents instead."
- So DCR is still allowed as a fallback, but it is deprecated.

**Client selection order (spec)**
1. "Use pre-registered client information for the server if the client has it available"
2. "Use Client ID Metadata Documents if the Authorization Server indicates that it supports them (via `client_id_metadata_document_supported` in OAuth Authorization Server Metadata)"
3. "Use Dynamic Client Registration as a fallback if the Authorization Server supports it (via `registration_endpoint` …)"
4. "Prompt the user to enter the client information if no other option is available"

**What the AS advertises**
- `{"client_id_metadata_document_supported": true}` in RFC 8414 metadata. (client-registration page)
- -00 §5: "client_id_metadata_document_supported: OPTIONAL. Boolean value".
- -03 §8 contradicts itself. It says AS metadata "MUST include the following property", then labels the property "OPTIONAL".

**How a URL client_id is recognised**
- Spec: the AS "**SHOULD** fetch metadata documents when encountering URL-formatted client_ids".
- Spec, client side: "The `client_id` URL **MUST** use the "https" scheme and contain a path component, e.g. `https://example.com/client.json`".
- -00 §3: the URL "MUST have an "https" scheme", "MUST contain a path component", "MUST NOT contain single-dot or double-dot path segments", "MUST NOT contain a fragment component", "MUST NOT contain a username or password", and "SHOULD NOT include a query string component". (Checked against the raw -00 .txt.)
- -03 §3 (para): adds that the path must not be `/`. URLs are compared by plain string; the AS must not normalise them.
- The spec defines no other recognition rule. Inference: treat any `client_id` that parses as an `https://` URL with a path as a CIMD client_id.

**Fetching and validating: the MUSTs in the MCP spec**
- "**MUST** validate that the fetched document's `client_id` matches the URL exactly"
- "**MUST** validate redirect URIs presented in an authorization request against those in the metadata document"
- "**MUST** validate the document structure is valid JSON and contains required fields"
- Required fields, from the client rules: "`client_id`, `client_name`, `redirect_uris`".
- "**SHOULD** cache metadata respecting HTTP cache headers"
- The flow diagram shows a failure path that returns "error=invalid_client or invalid_request".
- -00 §4.3: "If fetching the metadata document fails, the authorization server SHOULD abort the authorization request."

**Redirect URI matching**
- Spec: "Authorization servers **MUST** validate exact redirect URIs against pre-registered values".
- -00 §4.5: "MUST ensure that the redirect URI in a request is an exact match of a registered redirect URI."
- -03 §4.2: "exact match (using simple string comparison) … An exception is made for redirect URIs on the loopback network interface, which allow for randomly assigned ports."
- Claude Code needs that loopback exception (see section 2).

**Caching**
- -00 §4.4: "SHOULD respect HTTP cache headers [RFC9111] … but MAY define its own upper and/or lower bounds on an acceptable cache lifetime".
- -00 §4.4: "MUST NOT cache error responses … also MUST NOT cache documents which are invalid or malformed."
  - How nomisod applies it (M1): no error response or invalid document is ever cached. A client_id whose fetch failed is only not *refetched* for 1 minute (a throttle with no stored response), so one bad URL can't be used to make the server fetch in a loop.
- -03 §6.2: "SHOULD enforce a maximum effective cache duration regardless of the cache directives" and "SHOULD also enforce a minimum effective cache duration when none is otherwise indicated."
- -03 §6.2: "The Expires HTTP header need not be honored".
- Numeric cache lifetimes are not documented.

**SSRF and other fetch precautions**
- The MCP spec only says the AS "**SHOULD** consider … (SSRF) risks" and points to the draft. It gives no specifics, timeouts or size limits.
- -00 §6.5: "SHOULD avoid fetching any URLs using private or loopback addresses and consider network policies".
- -00 §6.6: "The recommended maximum response size for client metadata documents is 5 kilobytes."
- -03 is stricter:
  - "MUST NOT fetch a Client ID Metadata Document URL or any URLs contained within a Client ID Metadata Document that resolve to special-use IP addresses as defined in [RFC6890]."
  - "SHOULD follow the recommendations in [OWASP.SSRF]."
  - A loopback exception exists for development only, and "MUST NOT apply this exception in production".
  - "MUST be served with a 200 OK … MUST treat all other HTTP status codes as an error".
  - "MUST NOT automatically follow HTTP redirects".
  - "The recommended maximum size to read is 5 kilobytes."
- Fetch timeouts are not documented.
- DNS-rebinding guidance is not documented. Inference: check the IP the request actually dials, for example in a custom `net.Dialer.Control`, not only the IP from an earlier DNS lookup.

**Consent screen, localhost and trust policy**
- Spec: the AS "**SHOULD** display additional warnings for `localhost`-only redirect URIs" and "**MUST** clearly display the redirect URI hostname during authorization".
- Spec: the AS "**MAY** implement domain-based trust policies". This allows an allowlist of client_id hosts.
- Conflict on what to display:
  - The MCP flow diagram says "Display consent page with client_name".
  - -00 §6.4 says "SHOULD display the hostname of the client_id".
  - Claude's docs say to "name the host of the client_id URL as the app asking for access, not the document's `client_name`, because the document is self-asserted".
  - Inference: show the client_id host prominently. `client_name` can be secondary.

**Auth method and iss (-03)**
- -03 §4.1 (para): shared-secret methods (`client_secret_basic`, `client_secret_post`, `client_secret_jwt`) and `client_secret` are forbidden in CIMD.
- -03: "When a Client ID Metadata Document contains neither the token_endpoint_auth_method property … nor the token_endpoint_auth_methods_supported property …, the authorization server MUST assume the token endpoint authentication method of none."
- -03 §7: "The authorization response MUST include the iss parameter, as defined in [RFC9207]."
- The MCP spec only says the AS "**SHOULD** include the `iss` parameter … including error responses". An AS that includes `iss` "**MUST** advertise" `authorization_response_iss_parameter_supported: true`.

**Other AS requirements from the MCP spec that M1 must meet**
- If `code_challenge_methods_supported` is absent, the client "**MUST** refuse to proceed".
- "For public clients, authorization servers **MUST** rotate refresh tokens".
- "All authorization server endpoints **MUST** be served over HTTPS."
- "All redirect URIs **MUST** be either `localhost` or use HTTPS."

---

## 2. Claude and ChatGPT: CIMD, DCR, or both

### Claude (claude.ai custom connectors)

Sources:
- https://claude.com/docs/connectors/building/authentication
- https://claude.com/docs/connectors/building/lazy-authentication
- https://claude.com/docs/connectors/custom/add-unlisted
- https://claude.com/docs/connectors/building/troubleshooting

**Supports both, prefers CIMD**
- The supported-types table lists both `oauth_dcr` and `oauth_cimd` as "Supported by default".
- "Claude normally selects CIMD only when your authorization server metadata advertises both `"client_id_metadata_document_supported": true` and `"none"` in `token_endpoint_auth_methods_supported`, and otherwise falls back to DCR."
- The add-unlisted dialog calls CIMD "the recommended option. The server reads Claude's client details from a Client ID Metadata Document that Anthropic hosts."
- On DCR: "DCR causes Claude to register a new client on every fresh connection".

**client_id URL for claude.ai, Desktop, mobile and Cowork: not documented**
- The docs only say "the Client ID Metadata Document that Anthropic hosts for it".
- Do not assume it equals the Claude Code URL. Record the real value from the first M1 connect, from the `client_id` in the `/authorize` log line.

**Hosted-app redirect URI**
- `https://claude.ai/api/mcp/auth_callback`. "register exactly this redirect URI".

**Claude Code**
- client_id: `https://claude.ai/oauth/claude-code-client-metadata`.
- Document as fetched on 9 Dec:
  `{"client_id":"https://claude.ai/oauth/claude-code-client-metadata","client_name":"Claude Code","client_uri":"https://claude.ai","redirect_uris":["http://localhost/callback","http://127.0.0.1/callback"],"grant_types":["authorization_code","refresh_token"],"response_types":["code"],"token_endpoint_auth_method":"none"}`
- Match the loopback URIs with the port ignored, for `localhost` as well as `127.0.0.1`.

**Confidential variant**
- "If your metadata lists `private_key_jwt`, Claude can instead present a second metadata document, whose URL ends in `/confidential_client`".

**Other limits**
- `offline_access` is appended when the AS metadata lists it in `scopes_supported`.
- Claude caches discovery metadata for about 5 minutes.
- Discovery, registration and token endpoints get 10 s. Refresh requests get 30 s.

### ChatGPT (custom MCP servers / plugins)

Source: https://developers.openai.com/plugins/build/auth. The page came back as a summary (para); only the quoted fragments are verbatim.

**Supports both, prefers CIMD**
- "ChatGPT prioritizes CIMD when it is available, but the plugin builder can choose DCR when both CIMD and DCR are available."
- DCR is still supported. ChatGPT calls `registration_endpoint` "once for the MCP server connection".

**client_id URL**
- If the AS meets the issuer identification requirements, ChatGPT "uses the stable `https://chatgpt.com/oauth/client.json`".
- Otherwise it uses `https://chatgpt.com/oauth/{callback_id}/client.json`.

**Issuer identification requirements (para)**
- `authorization_response_iss_parameter_supported: true`.
- The same issuer identifier in the AS metadata and in the protected resource metadata.
- An exact-match `iss` in every authorization response, including errors.

**Redirect URI**
- With issuer identification: `https://chatgpt.com/connector_platform_oauth_redirect`.
- Without it: `https://chatgpt.com/connector/oauth/{callback_id}`.

**Live CIMD document**
- Fetched from https://chatgpt.com/oauth/client.json on 9 Dec:
  `{"client_id":"https://chatgpt.com/oauth/client.json","client_uri":"https://chatgpt.com/","redirect_uris":["https://chatgpt.com/connector_platform_oauth_redirect"],"client_name":"ChatGPT","logo_uri":"https://persistent.oaistatic.com/sonic/misc/openai-logo.png","token_endpoint_auth_method":"private_key_jwt","token_endpoint_auth_methods_supported":["none","private_key_jwt"],"grant_types":["authorization_code","refresh_token","urn:ietf:params:oauth:grant-type:jwt-bearer"],"response_types":["code"],"token_endpoint_auth_signing_alg":"RS256","jwks_uri":"https://chatgpt.com/oauth/jwks.json"}`

**Auth method**
- (para) ChatGPT supports `none` and `private_key_jwt` for CIMD.
- "ChatGPT selects a method from the intersection of those sets."
- So an AS that advertises only `none` should get a public-client token exchange. That is inference from the intersection rule; TEST it.

**Resource parameter**
- ChatGPT sends `resource=` on both the authorize and token requests.

### Inference for nomisod (not from a single source; verify in M1 tests)

**AS metadata to publish**
- `client_id_metadata_document_supported: true`
- `token_endpoint_auth_methods_supported: ["none"]`
- `code_challenge_methods_supported: ["S256"]`
- `authorization_response_iss_parameter_supported: true`, and always return `iss`
- `grant_types_supported: ["authorization_code","refresh_token"]`

With that metadata, both clients should pick CIMD as public clients, and ChatGPT should use its stable client_id and redirect.

**DCR**
- DCR can be left out: it is deprecated, and neither client needs it when CIMD is advertised this way.
- If Claude unexpectedly falls back to DCR, the fix is adding a `registration_endpoint`.

**Optional trust policy**
- Accept client_id hosts `claude.ai` and `chatgpt.com` only.
- The claude.ai hosted-app client_id is undocumented, so allowlist by host, not by full URL.

---

## 3. Resend

Sources:
- https://resend.com/docs/api-reference/introduction
- https://resend.com/docs/api-reference/emails/send-email
- https://resend.com/docs/api-reference/rate-limit
- https://resend.com/pricing
- https://resend.com/docs/dashboard/domains/introduction
- https://resend.com/docs/knowledge-base/cloudflare
- https://resend.com/docs/dashboard/domains/custom-return-path
- https://resend.com/docs/dashboard/domains/dmarc
- https://resend.com/docs/send-with-go
- https://github.com/resend/resend-go

**Endpoint and headers**
- `POST https://api.resend.com/emails`. "The API does not support **HTTP**."
- Auth: "add an *Authorization* header with the contents of the header being `Bearer re_xxxxxxxxx`".
- **User-Agent is mandatory.** "All API requests must include a `User-Agent` header." "Requests without this header will be rejected with a `403` status code" (error code `1010`).
  - Go's `net/http` sends `Go-http-client/1.1` by default (general Go behaviour). Set an explicit `User-Agent` anyway.
- Official curl example headers: `Authorization: Bearer re_xxxxxxxxx` and `Content-Type: application/json`.

**Body fields** (from the raw doc page)
- `from` (string, required), e.g. `"Acme <onboarding@resend.dev>"`.
- `to` (string or string[], required), max 50 recipients.
- `subject` (string, required).
- `html` (string).
- `text` (string). "If not provided, the HTML will be used to generate a plain text version. You can opt out of this behavior by setting value to an empty string."
- Also `cc`, `bcc`, `headers` (object), `attachments` (max 40 MB per email after Base64), `tags` (`{name, value}`, max 256 chars each), and `template`.
- Reply-to and scheduling exist. The page names reply-to `reply_to` in a template note; the schedule field's name is not shown in the rendered doc.
- Response: `{"id": "<uuid>"}`.

**Idempotency**
- Header `Idempotency-Key`: "Use a **unique key per API request**", "expire after **24 hours**", "maximum length of **256 characters**".

**Rate limits and free tier**
- "The default maximum rate limit is **10 requests per second per team**." It applies across all API keys. Exceeding it returns `429`.
- Rate-limit headers: `ratelimit-limit`, `ratelimit-remaining`, `ratelimit-reset`, `retry-after`.
- Quota headers: `x-resend-daily-quota` ("Only sent to free plan users") and `x-resend-monthly-quota`.
- Quota overruns return 429 with `daily_quota_exceeded` or `monthly_quota_exceeded`.
- Free plan (pricing page, para):
  - 3,000 emails per month.
  - "The Free plan is limited to 100 emails per day."
  - 3 custom domains, 30-day data retention, 1 webhook endpoint.
- The daily quota is a UTC calendar day that "resets at midnight UTC".

**Domain DNS records** (Cloudflare guide; the values shown there are placeholders)
- Always copy the real values from the domain page in Resend.

| Type | Name | Value | Labelled as |
|---|---|---|---|
| MX | `send` | `feedback-smtp.<region>.amazonses.com`, priority 10 | "MX SPF Record" |
| TXT | `send` | `"v=spf1 include:amazonses.com ~all"` | SPF |
| TXT | `resend._domainkey` | DKIM public key from the dashboard | DKIM |
| MX (optional) | `inbound` | `inbound-smtp.<region>.amazonaws.com` | only for receiving |

- On Cloudflare, set the DKIM record to DNS Only, not proxied.
- Bounce or return path:
  - The Cloudflare guide does not state a bounce purpose for the MX; it only labels it "MX SPF Record".
  - The return-path page says: "By default, Resend uses the `send` subdomain for the Return-Path address."
  - Inference: the `send` MX and SPF records serve the Return-Path (bounce) domain.
- Some domains get CNAMEs instead: "Domains that show `CNAME` records for sending use your Return-Path subdomain for one record and an `r`-prefixed sibling for the other." Use whatever the dashboard shows.
- The Return-Path "is set when the domain is created and cannot be changed afterwards".
- Use a subdomain: "We recommend sending your emails from one or more subdomains" (e.g. `updates.example.com`).

**DMARC**
- Recommended, not required. It is listed as a step "to build trust and improve inbox placement".
- Start with TXT at `_dmarc`: `v=DMARC1; p=none; rua=mailto:dmarcreports@example.com;`.
- Then "upgrade your Policy to `p=quarantine;`" once DMARC passes, and later to `reject`.
- "An email must pass either SPF or DKIM checks (but not necessarily both) to achieve DMARC compliance."

**Go SDK**
- It exists: "Resend's Official Go SDK", module `github.com/resend/resend-go/v4`.
- Latest release v4.15.0, 26 Nov 2026.
- Plain `net/http` is enough for one POST.

---

## 4. Litestream with Cloudflare R2

Sources:
- https://github.com/benbjohnson/litestream/releases
- https://litestream.io/guides/s3-compatible/ (the old `/guides/cloudflare-r2/` URL returns 404)
- https://litestream.io/reference/config/
- https://litestream.io/reference/restore/
- https://litestream.io/docs/troubleshooting/

**Version**
- **v0.5.20**, released 8 Dec 2026. The previous release was v0.5.19 on 2 Dec.
- The release notes do not mention R2.
- Supported platforms: Linux and macOS. Windows "is NOT an officially supported platform".

**Replica config for R2** (verbatim from the S3-compatible guide)
```yaml
dbs:
  - path: /path/to/db
    replica:
      type: s3
      bucket: mybucket
      path: db
      endpoint: ${CF_ACCOUNT_ID}.r2.cloudflarestorage.com
      region: auto
      access-key-id: ${R2_ACCESS_KEY}
      secret-access-key: ${R2_SECRET_KEY}
```

**Config notes**
- Use singular `replica:`. "Database configuration has been simplified to use a single `replica` field instead of the deprecated `replicas` array." (config reference)
- Region: "Region should be set to `auto` (or `us-east-1` for compatibility)".
- Token: "Create API tokens in the R2 section with "Object Read & Write" permissions".
- Path style: `force-path-style` is not needed. The compatibility matrix says R2 force-path-style "No", and "R2 supports both path-style and virtual-hosted style addressing".
- Auto-detection: `*.r2.cloudflarestorage.com` gets "`sign-payload: true`, `concurrency: 2`" automatically.
  - "v0.5.8 Litestream automatically sets `concurrency=2` for R2 endpoints to avoid R2's strict concurrent upload limits".
  - Since v0.5.4 it "automatically disables `aws-chunked` content encoding for all S3-compatible providers".
- Endpoint scheme:
  - "If your endpoint URL doesn't include a scheme, HTTPS is assumed".
  - The troubleshooting advice for `InvalidEndpoint` errors is "Remove the scheme from the endpoint if specifying separately".
  - The R2 example has no scheme.
- EU data: "Jurisdiction-specific endpoints available for EU data residency: `${ACCOUNT_ID}.eu.r2.cloudflarestorage.com`".
- Credentials (para): config values first, then `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`, then the `LITESTREAM_ACCESS_KEY_ID`/`LITESTREAM_SECRET_ACCESS_KEY` variants.
- `${VAR}` expansion is on by default; v0.5.20 adds `${VAR:-default}`.
  - Re-checked 10 Dec 2026 (PR 12): the config page documents only `$VAR` and `${VAR}`. `${VAR:-default}` is in the v0.5.20 source (`cmd/litestream/main.go`, `ParseConfig`) but not on the page, so `deploy/litestream/litestream.yml` doesn't use it.
- Retention (para): global `snapshot.retention`, default `24h`. Snapshot interval default `24h`.

**Restore**
- `litestream restore [arguments] DB_PATH` restores a database from the config file. `litestream restore [arguments] REPLICA_URL` works "without using the Litestream configuration file".
- Flags:
  - `-o PATH`
  - `-config PATH` (default `/etc/litestream.yml`)
  - `-timestamp`
  - `-txid`
  - `-if-db-not-exists`
  - `-if-replica-exists`
  - `-parallelism` (default 8)
  - `-force`
  - `-integrity-check`
  - `-dry-run`
- "Restoration will only run if the output database file does not exist", unless `-force` is given.
- Startup pattern from the docs: `litestream restore -if-db-not-exists -if-replica-exists /var/lib/db`.
- A replica URL with `?endpoint=` is shown only for other providers (MinIO, Neon), not R2. For R2 the documented path is restore with `-config`.

**R2 caveats** (troubleshooting page)
- "Cloudflare R2 has a known issue where `DeleteObjects` API calls may return HTTP 200 with objects listed as "Deleted"" "but the files are not actually removed from storage."
- The fix is an R2 Object Lifecycle rule on the replica prefix.
  - "This is a fallback, not a replacement for Litestream's retention".
  - "Set lifecycle days higher than your Litestream retention to avoid premature deletion".
- With bucket versioning on, deletes become "delete markers" and old versions are kept.
- Concurrency is auto-limited to 2, as above.

---

## 5. Claude API for server jobs

Sources:
- https://platform.claude.com/docs/en/models/overview
- https://platform.claude.com/docs/en/api/overview
- https://platform.claude.com/docs/en/api/versioning
- https://github.com/anthropics/anthropic-sdk-go/releases

**Models**
- The docs' general advice: "If you're unsure which model to use, start with Claude Opus 5.5 for most workloads." So the small and mid tiers below are the current models in those tiers, not the docs' default pick.

| Tier | Model | API ID | Doc description | Price per MTok (in / out) | Default effort |
|---|---|---|---|---|---|
| Small | Claude Haiku 5.5 | `claude-haiku-5-5` | "For high-volume, latency-sensitive tasks such as classification, extraction, and routing" | from $0.10 / from $0.50 | `medium` |
| Mid | Claude Sonnet 5.5 | `claude-sonnet-5-5` | "The best combination of speed and intelligence" | $2 / $10 | `high` |
| Top (docs' default) | Claude Opus 5.5 | `claude-opus-5-5` | — | $4 / $20 | — |

- All have a 1M context and 128K max output.
- "Every Claude model ID is a pinned snapshot, including the dateless IDs".

**Endpoint**
- "The Claude API is a RESTful API at `https://api.anthropic.com`". Messages API: "`POST /v1/messages`".

**Headers** (API overview table)
- `Authorization: Bearer <token>`, where the token is an access token or a Developer API key. It is required "unless `x-api-key` is set".
- `x-api-key`: "A Developer API key. Legacy fallback for `Authorization`."
- `anthropic-version`: required. The example value is **`2026-10-21`**.
- `content-type: application/json`: required.

**API version 2026-10-21**
- "Anthropic recommends using the latest API version whenever possible."
- What changes: "The `temperature`, `top_p`, and `top_k` request parameters are removed. A request that sends any of them returns a 400 error on every model."
- `2023-06-01` is still listed in the version history. The page does not say it is removed.

**Go SDK** (optional; plain `net/http` works)
- Module `github.com/anthropics/anthropic-sdk-go/v2`, latest v2.19.0, 7 Dec 2026, `go 1.25`.

### Re-checked 10 Dec 2026 (PR 6, `m1-llm`)

Fetched through the Claude docs server on 10 Dec 2026. The `internal/llm` code cites these pages next to what relies on them.

Unchanged from 9 Dec: the endpoint (`POST /v1/messages` on `https://api.anthropic.com`); the header table (`Authorization: Bearer <token>`, `x-api-key` "Legacy fallback for `Authorization`", `anthropic-version` and `content-type: application/json` required); `2026-10-21` as the latest version, with "The `temperature`, `top_p`, and `top_k` request parameters are removed. A request that sends any of them returns a 400 error on every model"; the model IDs `claude-haiku-5-5` and `claude-sonnet-5-5`, 1M context, 128K max output.

Different from 9 Dec:
- **Go SDK:** latest is **v2.20.0, tagged 9 Dec 2026** (module proxy), not v2.19.0. Its `go.mod` requires the AWS and Google Cloud SDKs, OpenTelemetry, `tidwall/gjson` and `sjson`, among others. PR 6 uses plain `net/http` (see the commit message).
- **Haiku 5.5 price** (https://platform.claude.com/docs/en/about-claude/pricing): "for prompts up to 100,000 tokens" $0.10 input / $0.50 output per MTok; over 100,000 tokens $0.50 / $2.50. Sonnet 5.5: $2 / $10. Cache reads on Sonnet 5.5 are 0.05x the base input price.

Not in the 9 Dec notes:
- **Structured outputs** (https://platform.claude.com/docs/en/build-with-claude/structured-outputs): `output_config.format` = `{"type": "json_schema", "schema": ...}`; supported on `claude-haiku-5-5` and `claude-sonnet-5-5`. Not supported: `oneOf`, `not`, recursive schemas, "Numerical constraints (such as `minimum`, `maximum`, `multipleOf`)", "String constraints (`minLength`, `maxLength`)", "Array constraints beyond `minItems` of 0 or 1", `additionalProperties` other than `false`; "If you use an unsupported feature, you'll receive a 400 error". Output may not match the schema on `stop_reason: "refusal"` or `"max_tokens"`, and enum capitalisation is not guaranteed. Explicit limits: 24 optional parameters and 16 union-typed parameters per request. The page does not say whether the root may be an array.
- **Response** (https://platform.claude.com/docs/en/api/messages/create): content blocks include `text`, `thinking` and `redacted_thinking`; `stop_reason` is one of `end_turn`, `max_tokens`, `stop_sequence`, `tool_use`, `pause_turn`, `refusal`, `model_context_window_exceeded`; "Total input tokens in a request is the summation of `input_tokens`, `cache_creation_input_tokens`, and `cache_read_input_tokens`"; `output_tokens` includes thinking (`output_tokens_details.thinking_tokens` "Always ≤ `output_tokens`").
- **Errors** (https://platform.claude.com/docs/en/api/errors): body `{"type": "error", "error": {"type", "message", "details": {"error_code"}}, "request_id"}`; 400 `invalid_request_error`, 401 `authentication_error`, 403 `permission_error`, 404, 409, 413 `request_too_large`, 429 `rate_limit_error`, 500 `api_error`, 504 `timeout_error`, 529 `overloaded_error`. "Without the SDK, follow `x-should-retry` and `retry-after` in your own code and use backoff and a retry limit." A spend-cap 429 has `error_code` `enforced_spend_limit_reached` and no `retry-after`, and "keeps failing until access resumes".
- **Rate limits** (https://platform.claude.com/docs/en/api/rate-limits): `retry-after` is "The number of seconds to wait until you can retry the request"; `anthropic-ratelimit-*` headers report limits, remaining and reset times.
- **Prompt caching** (https://platform.claude.com/docs/en/build-with-claude/prompt-caching): the minimum cacheable prompt is 512 tokens on Haiku 5.5 and Sonnet 5.5; shorter prefixes are processed without caching and no error. Not used in PR 6: the job prompts do not exist yet. Revisit with `place` (PR 15), which runs about 30 times a day with the same system prompt and schema.
- **Token counting** (https://platform.claude.com/docs/en/build-with-claude/token-counting): `POST /v1/messages/count_tokens` takes the same inputs as a message and returns `{"input_tokens": N}`; "The token count is an **estimate**"; "Token counting is **free to use**" with its own per-minute request limits. Not used in PR 6: usage comes from each response. PR 20 (caps) may use it to check a request before sending.
- **Retries, as built:** the errors page says the SDK follows `x-should-retry` both ways ("If the response has an `x-should-retry` header (`true` or `false`), the SDK follows it"). `internal/llm` lets `false` stop a retry but does not let `true` add one: no 4xx other than 429 is retried.

### Re-checked 10 Dec 2026 (PR 20, `m3-caps`)

Fetched through the Claude docs server on 10 Dec 2026: https://platform.claude.com/docs/en/about-claude/pricing. Sections read: "Model pricing", "Prompt caching" (the multiplier table), "Data residency pricing", "Long context pricing", "Tool use pricing", and "Additional pricing considerations" with the FAQ. The rest of the page (cloud platforms, batch, fast mode, specific tools, Managed Agents) was not read. The whole page was searched for "structured", with no match. Only the pricing page was fetched for this PR. The token-counting and structured-outputs pages were not re-read; the token-counting notes above are from PR 6.

- **Prices:** unchanged from the PR 6 check.
  - Haiku 5.5: "for prompts up to 100,000 tokens" $0.10 input / $0.50 output per MTok, and "for prompts over 100,000 tokens" $0.50 / $2.50.
  - Sonnet 5.5: $2 / $10.
  - Opus 5.5: $4 / $20.
- **Long context pricing:** "Claude Haiku 5.5 is priced by prompt length: a request whose prompt is over 100,000 tokens pays higher prices. A request's prompt length counts all of its input tokens, including cache reads and cache writes. Each request is priced on its own". So the tier is decided per call, from the same total that `llm_usage.in_tokens` stores. Other Claude 4.6 and later models charge the same rate across the full 1M context.
- **Cache prices:**
  - "5-minute cache write | 1.25x base input price"; "1-hour cache write | 2x base input price".
  - Cache hits on Sonnet 5.5 are "0.05x the base input price" ($0.10 per MTok). Haiku 5.5 cache hits cost $0.01, or $0.05 over 100,000 tokens.
  - `llm_usage` does not separate cache tokens, so the cost report prices every input token as plain input.
- **Tool-use overhead:** "the API also automatically includes a special system prompt for the model that enables tool use": 286 tokens on Haiku 5.5 and Sonnet 5.5 (tool choice auto or none).
  - The page lists no such figure for structured outputs.
  - Inference: the caps' reservation allows 1,000 tokens of overhead per request.
- **Tokenizer:** Claude 4.7 and later models use "a newer tokenizer" that "produces approximately 30% more tokens for the same text". The reservation's half a token per byte is meant to stay above that for prose and JSON. It is an estimate, not a bound.
- **Data residency:** "specifying US-only inference through the `inference_geo` parameter incurs a 1.1x multiplier on all token pricing categories". `internal/llm` does not set `inference_geo`, so global (standard) pricing applies.
- **Not used:** `count_tokens`. Admitting a call would then need a network call, it does not work with the replaying fake, and its count is also "an estimate". The caps estimate the input from the request's size instead.

### Re-checked 10 Dec 2026 (PR 19, `m3-review`)

Fetched through the Claude docs server on 10 Dec 2026: https://platform.claude.com/docs/en/build-with-claude/structured-outputs, sections "JSON Schema limitations" and "Schema complexity limits" only.

- Unchanged from the PR 6 notes: `minItems` "only values 0 and 1 supported"; `minLength`, `maxLength` and array constraints beyond `minItems` of 0 or 1 are not supported; `additionalProperties` must be `false`.
- **Nesting:** no depth limit is named. The explicit limits are 20 strict tools, 24 optional parameters and 16 parameters with union types per request; beyond them, "additional internal limits on the compiled grammar size" answer 400 "Schema is too complex for compilation", and "Deeply nested objects with optional fields compound the complexity". Review's schema nests three levels (insights, sentences, entry ids) with every field required and no unions, so it uses none of the counted budget.

## 6. MCP endpoint (PR 4)

Checked 10 Dec 2026. The Go MCP SDK stays at v1.9.1; nothing new was needed, so its release notes were not re-read. SDK behaviour below was read from the v1.9.1 source in the module cache.

- **Origin and DNS rebinding** (https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/streamable-http): "Servers **MUST** validate the `Origin` header on all incoming connections to prevent DNS rebinding attacks. If the `Origin` header is present and invalid, servers **MUST** respond with HTTP 403 Forbidden." The same page drops sessions and the GET stream in 2026-07-28; for older clients a server "**SHOULD**" answer GET or DELETE with 405 and ignore `Mcp-Session-Id`.
- **SDK check** (`mcp/streamable.go`, v1.9.1): unless `DisableLocalhostProtection` is set, a request whose local address is loopback and whose `Host` is not gets 403, so a proxy on the same machine that forwards the public `Host` is refused. `CrossOriginProtection` is deprecated in favour of wrapping the handler. `/mcp` turns the SDK check off and checks `Host` and `Origin` itself (PRD section 5).
- **SDK client** (v1.9.1): at its default version (2026-07-28) it calls `server/discover` and falls back to `initialize`; both deliver the server instructions. Stateless mode answers `tools/call` with no earlier `initialize`.
- **Tool annotations and errors** (https://modelcontextprotocol.io/specification/2026-07-28/server/tools): clients "**MUST** consider tool annotations to be untrusted unless they come from trusted servers"; input validation failures are tool execution errors (`isError: true`), which clients "**SHOULD**" pass to the model.
- **Claude directory rules** (https://claude.com/docs/connectors/building/review-criteria): "Every tool must include a `title` and the applicable hint: `readOnlyHint: true` for read-only tools, and `destructiveHint: true` for tools that modify or delete data." Descriptions should "state precisely what the tool does and when to invoke it" and not "tell Claude how to behave"; that is a directory rule and Nōmiso is an unlisted connector, so behaviour lives in the server instructions.
- **ChatGPT** (https://developers.openai.com/plugins/build/auth, summarised by the fetch tool): per-tool `securitySchemes` entries are `{"type": "oauth2", "scopes": [...]}` or `noauth`; the examples put them in `_meta` (one example shows them top level). A runtime error that asks for more access is `isError: true` with `_meta["mcp/www_authenticate"]` holding an **array** of challenge strings, which must include `error` and `error_description`, e.g. `error="insufficient_scope"`. "Your server must still verify the token, scopes, and audience on every invocation."

## 7. Paste box (PR 7)

Checked 10 Dec 2026.

- **Structured outputs**: not re-checked; section 5's notes from PR 6 cover it. The one gap they record, whether a schema's root may be an array, is avoided: extraction asks for `{"items": [...]}`.
- **Cloudflare origin timeout** (https://developers.cloudflare.com/support/troubleshooting/http-status-codes/cloudflare-5xx-errors/error-524/, summarised by the fetch tool; page modified 23 Jul 2026): error 524 means "the origin did not provide an HTTP response before the default 125 seconds". Only Enterprise plans can raise it. Extraction runs inline while the person waits, so `nomisod` gives it 100 seconds. Our Caddy block sets no timeout of its own; Caddy's defaults were not checked.
- **Cloudflare and origin errors** (https://developers.cloudflare.com/support/troubleshooting/http-status-codes/cloudflare-5xx-errors/error-502-504/, summarised by the fetch tool; page modified 12 Oct 2026): when the origin answers 502 or 504, "Cloudflare returns a Cloudflare-branded HTTP `502` or `504` error". The 503 page (https://developers.cloudflare.com/support/troubleshooting/http-status-codes/cloudflare-5xx-errors/error-503/, modified 23 Apr 2026) does not say whether an origin's 503 body reaches the visitor. So the paste box shows its failure messages with status 200.

## 8. Hook capture and the summariser (PR 9)

Checked 10 Dec 2026, against the field tables in `m0-results/hooks.md` (Claude Code 2.1.332, Codex 0.171.0). The headless and CLI reference pages came back from the fetch tool as raw text; the two hooks pages were quoted by its summariser, asked for verbatim sentences.

- **Claude Code `Stop`** (https://code.claude.com/docs/en/hooks): the input example has `session_id`, `transcript_path`, `cwd`, `permission_mode`, `hook_event_name`, `stop_hook_active`, `last_assistant_message`, `background_tasks` and `session_crons`, as M0 saw. "The transcript file is written asynchronously and may lag the in-memory conversation", and "the transcript file isn't guaranteed to include the final message at Stop time on all versions", so `last_assistant_message` stays the fallback. Exit 2 on `Stop` "Prevents Claude from stopping, continues the conversation"; "your stdout counts as JSON output only when you print one JSON object". `nomiso capture` exits 0 and prints nothing.
- **Claude Code `SessionEnd`** (same page): `reason` is `clear`, `resume`, `logout`, `prompt_input_exit` or `other`. "SessionEnd hooks have a default timeout of 1.5 seconds. It applies when you exit, run `/clear`, or switch sessions with interactive `/resume`." A per-hook `timeout` raises the budget "up to 60 seconds". The default command-hook timeout is 600 seconds.
- **Codex** (https://learn.chatgpt.com/docs/hooks): "`Stop` expects JSON on `stdout` when it exits `0`. Plain text output is invalid for this event." "Exit `0` with no output is treated as success and Codex continues." "If `timeout` is omitted, Codex uses `600` seconds for most hooks." "`SessionEnd` and `Interrupt` use `1` second by default and support up to `3` seconds." `SessionEnd` runs "when you archive or delete a conversation that's still open … or after a conversation has been idle and isn't open in any connected client for 30 minutes"; "For now, `reason` is always `other`." Common input: `session_id`, `transcript_path` ("Path to the session transcript file, if any"), `cwd`, `hook_event_name`, `model`; `turn_id` on turn-scoped hooks. "The transcript format isn't a stable interface for hooks and may change over time." "Commands run with the session `cwd` as their working directory."
- **Transcript shapes** (not documented by either tool): observed locally on 10 Dec 2026, field names only, in Claude Code transcripts and in Codex rollout files from November and December 2026. They are listed in `internal/cli/transcript.go`. Lines of any other shape are skipped.
- **`claude -p`** (https://code.claude.com/docs/en/headless and https://code.claude.com/docs/en/cli-reference): `cat file | claude -p "query"` "Process piped content"; "Piped stdin is capped at 10MB." "Claude Code exits with code 0 on success and a non-zero code when the run fails." "If you omit `--bare`, `claude -p` runs the hooks in a project's `.claude/settings.json` … even in a folder you've never trusted", hence the empty temporary directory and `NOMISO_INTERNAL=1` for user-level hooks. `--bare` is not used: "bare mode doesn't use your subscription login". `--tools`: "Use `""` to disable all". `--strict-mcp-config`: "Skip the MCP servers configured in places such as `.mcp.json`, `~/.claude.json`, or a plugin". `--no-session-persistence`: "sessions are not saved to disk and cannot be resumed. Print mode only." With v2.1.302 or later, `claude -p` runs start in Manual mode, where "a call that needs approval is denied".
- **Not tested here:** a real `claude -p` run with these flags (the default command), a real Claude Code or Codex hook calling `nomiso capture`, and `SessionEnd` from `/clear` and `/resume`. They wait for the user (PR 9 in `docs/prompts/M1-M3.md`).

## 9. Hook install, `nomiso doctor` and launchd (PR 10)

Checked 10 Dec 2026. The Claude Code and Codex pages were quoted by the fetch tool's summariser, asked for verbatim sentences; the git pages likewise; the two man pages were read on the build Mac.

**Claude Code: which file** (https://code.claude.com/docs/en/settings)
- `.claude/settings.local.json`: "You, in this one project only. Claude Code keeps it out of git when it creates the file; if you create it by hand, add it to `.gitignore` yourself." Claude Code adds `**/.claude/settings.local.json` to the global git excludes "the first time it writes the file"; a file nomiso creates is not covered, hence the line in `info/exclude`.
- "If you start Claude Code in a subdirectory of a git repository, it reads and writes that file at the repository root … In a worktree, it uses the file at the main checkout's root." Exceptions: "outside a git repository, when the repository root is your home directory, on Windows, or when the repository root or its `.git` or `.claude` entry isn't owned by your user." "Before v2.1.211, Claude Code kept the file in the starting directory."
- The shared `.claude/settings.json`: "Everyone working in the folder that contains it. In a git repository, commit it so teammates get it." Not used: committed, it would install the hook for every clone.
- https://code.claude.com/docs/en/worktrees, "What worktrees share with the main checkout": approvals in a worktree session go to "the main checkout's `.claude/settings.local.json`", and "All of these apply whether you create the worktree with `--worktree` or with `git worktree add`."

**Claude Code: hooks** (https://code.claude.com/docs/en/hooks)
- Hook locations include "`.claude/settings.local.json` (single project, not shareable)". "Hook entries merge across settings levels rather than replacing each other". "If you define the same handler in more than one settings file, it runs once."
- `Stop`: "no matcher support". `SessionEnd` matcher values: `clear`, `resume`, `logout`, `prompt_input_exit`, `other`; nomiso sets no matcher, so every reason captures.
- Workspace trust: "Interactive session: Claude Code holds back hooks from every settings file, including your own `~/.claude/settings.json`, until you accept the workspace trust dialog for the folder, or for a parent directory whose trust extends to it". Under `-p` the folder counts as trusted.
- "A command hook runs as exec form when `args` is set, and shell form when `args` is omitted." Shell form: "`sh -c` on macOS and Linux". The page gives no version for `args`; nomiso uses shell form with the path single-quoted when needed, the form Codex also runs (Inference: an older Claude Code that ignored `args` would run `nomiso` with no arguments, which exits 2, and exit 2 on `Stop` continues the session).
- "SessionEnd hooks have a default timeout of 1.5 seconds"; a per-hook `timeout` raises the budget "up to 60 seconds". nomiso sets none: capture exits within 900 ms.

**Codex: which file and trust** (https://learn.chatgpt.com/docs/hooks)
- Locations: system, user (`$CODEX_HOME/hooks.json`) and "trusted project (`.codex/hooks.json`)"; "In a linked Git worktree, a project layer can read hooks from the corresponding directory in the main checkout." No personal or untracked project file is documented (para).
- "Non-managed hooks must be reviewed and trusted before they run." "Codex records trust against the hook's current hash", so "new or changed hooks are marked for review and skipped until trusted." The page names no `config.toml` key for that state.
- "Codex combines matching hooks across sources"; the same command in two files can run twice (para). `Stop`: "`matcher` isn't currently used for this event." `SessionEnd`: "`matcher` filters `reason` for this event."

**Codex: source, not docs** (github.com/openai/codex, main branch, read 10 Dec 2026). Used only for what `nomiso doctor` reads, read-only, and reported as "trust recorded", never "trust matches":
- `codex-rs/hooks/src/lib.rs`, `hook_key`: a hook's state key is `{source}:{event}:{group_index}:{handler_index}`, which matches the `[hooks.state."<path>/.codex/hooks.json:stop:0:0"]` tables with a `trusted_hash` that Codex 0.171.0 wrote in M0 (event names in snake case: `stop`, `session_end`). So trust is positional: nomiso appends its group last.
- `codex-rs/hooks/src/engine/discovery.rs`, `hook_hash`: the hash is of Codex's own TOML rendering of the event, matcher and normalised handler; it was not reproduced here. `normalize_command_hook` clamps `SessionEnd` timeouts to 1 to 3 seconds.
- `codex-rs/config/src/loader/mod.rs`: project trust is looked up by exact keys, among them the main repository root for a linked worktree (`resolve_root_git_project_for_trust`); for a linked worktree, hooks come from the root checkout's `.codex/` (`root_checkout_hooks_folder_for_dir`, `merge_root_checkout_project_hooks`).

**git** (https://git-scm.com/docs/gitignore and https://git-scm.com/docs/gitrepository-layout)
- "Patterns which are specific to a particular repository but which do not need to be shared with other related repositories … should go into the `$GIT_COMMON_DIR/info/exclude` file." "a leading "/" in such patterns anchors the match at the root of the repository." Exclude patterns do not affect files git already tracks.
- `info`: "This directory is ignored if $GIT_COMMON_DIR is set and "$GIT_COMMON_DIR/info" will be used instead." `commondir`: "If the specified path is relative, it is relative to $GIT_DIR." nomiso reads `.git`, `gitdir:` and `commondir` itself, as capture does, rather than run `git rev-parse --git-common-dir`.

**launchd** (`man launchctl` and `man launchd.plist`, macOS on the build Mac, 10 Dec 2026)
- `bootstrap | bootout domain-target [service-path …] | service-target`; `gui/<uid>/[service-name]` targets the user's GUI login domain. `print`: "This output is NOT API in any sense at all", so `nomiso doctor` uses only its exit status.
- `Program` "must be an absolute path"; `ProgramArguments` follows execvp(3). `StartInterval`: "causes the job to be started every N seconds", missed while asleep. `RunAtLoad`: "launched once at the time the job is loaded … This key should be avoided, as speculative job launches have an adverse effect on system-boot and user-login scenarios"; kept for the run at login the PR 10 brief asks for, since a flush with nothing to do exits at once. `EnvironmentVariables`, `StandardOutPath`, `StandardErrorPath`, `WorkingDirectory`, `Umask`, `ProcessType` (`Background`) and `LowPriorityIO` as described there.

**Not tested here:** a real Claude Code or Codex session running the installed hooks (in a plain checkout or a linked worktree), the Codex `/hooks` review of them, and loading the job with `launchctl bootstrap`. Tests write the plist to a temporary directory and lint it with `plutil -lint`; they never load it. These wait for the user (PR 10 in `docs/prompts/M1-M3.md`).
