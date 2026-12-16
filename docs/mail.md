# Mail

nomisod sends email for sign-in codes and invitations only. It sends no digest or meeting email.

Sign-in always needs the emailed code or link. So without working mail, nobody can sign in.

## Which provider to use

`NOMISO_MAIL_PROVIDER` chooses how mail goes out.

| `NOMISO_MAIL_PROVIDER` | Use it when | Needs |
|---|---|---|
| `smtp` | You send through a standard SMTP server | `NOMISO_SMTP_HOST`, `NOMISO_MAIL_FROM` |
| `resend` | You send through the Resend API | `RESEND_API_KEY`, `NOMISO_MAIL_FROM` |
| `dev` | You develop on your own machine. Each email is written to a file. Development only | `NOMISO_DEV_MAILDIR` |
| `disabled` | The server must not send mail. Nobody can sign in | nothing |

With `NOMISO_MAIL_PROVIDER` empty, nomisod picks a provider the way it did before this setting existed:

1. `resend`, if `RESEND_API_KEY` and `NOMISO_MAIL_FROM` are both set;
2. else `dev`, if `NOMISO_DEV_MAILDIR` is set;
3. else `disabled`.

SMTP is never picked this way.

Settings are checked at start-up. A provider that is missing a setting it needs stops nomisod, with an error that names the variable. The start-up log says which provider was chosen. It never shows a key, a password or a message body.

## Variables

`config.env` holds the settings and `secrets.env` holds the two secrets. On a server, both files sit next to `compose.yaml`. The repository holds only `deploy/nomisod/config.env.example` and `secrets.env.example`, which describe them.

| Variable | File | Meaning |
|---|---|---|
| `NOMISO_MAIL_PROVIDER` | config | `smtp`, `resend`, `dev` or `disabled` (lower case). Empty: picked automatically, as described above |
| `NOMISO_MAIL_FROM` | config | The sender, such as `Nomiso <signin@example.com>` |
| `NOMISO_SMTP_HOST` | config | The SMTP server's host name, such as `smtp.example.com` |
| `NOMISO_SMTP_PORT` | config | Default `587` |
| `NOMISO_SMTP_TLS` | config | `starttls` (default), `implicit` or `none` (see below) |
| `NOMISO_SMTP_USERNAME` | config | The SMTP account. Empty: no AUTH |
| `NOMISO_SMTP_PASSWORD` | secrets | Its password. Set it with the username, or leave both empty |
| `RESEND_API_KEY` | secrets | A Resend key with sending access |
| `NOMISO_DEV_MAILDIR` | never on a server | Where `dev` writes the emails |

If a `NOMISO_SMTP_*` variable is set while the provider is not `smtp`, nomisod still starts and logs a warning.

## Before you turn a provider on

### Resend

- You need a domain verified in Resend, which means adding its DNS records.
- `NOMISO_MAIL_FROM` must be an address on that domain.
- Each sign-in email carries an idempotency key, which Resend keeps for 24 hours. So a retried send is delivered only once.

### SMTP

TLS modes:

- `starttls` (port 587) connects and then asks for STARTTLS. If the server does not offer STARTTLS, the send fails. nomisod never continues without encryption.
- `implicit` (port 465) uses TLS from the first byte.
- `none` sends without TLS. It is allowed only when the server is on the same machine: `localhost`, `127.0.0.0/8` or `::1`, such as a local Mailpit. With a username, only `localhost`, `127.0.0.1` or `::1` are allowed, because Go's `net/smtp` sends AUTH without TLS to no other name. Any other host stops nomisod at start-up.

A Mailpit that is another Compose service has a host name that is not on this machine, so nomisod refuses it at start-up. Use `dev` instead, which writes the emails to files.

Also check:

- Certificate: checked against the system's trusted certificates, for the name in `NOMISO_SMTP_HOST`.
- AUTH: AUTH PLAIN only (no LOGIN, CRAM-MD5 or OAuth). It is sent only over TLS, or with `none` to `localhost`, `127.0.0.1` or `::1`.
- Errors: a refused AUTH or a refused message is logged with the server's reply code only. The server's text may quote the password or the sign-in link.
- Connection: each message uses its own connection. A whole send gets at most 30 seconds. nomisod introduces itself as `localhost` in EHLO.
- Message format: each message has these headers: From, To, Subject (encoded per RFC 2047 when it is not ASCII), Date, Message-ID and MIME-Version. The body is quoted-printable UTF-8.
- Duplicates: SMTP has no idempotency key. If a send is retried after an error, the message may arrive twice. For example, the connection can drop just after the server accepted the message. Sign-in sends each email once and does not retry.
- Testing: SMTP was tested against an in-process test server only. Try it with your provider before you rely on it.

### dev

Every email, sign-in codes included, is written as a file to `NOMISO_DEV_MAILDIR`. Anyone who can read that directory can sign in as anyone.

- Each file is mode 0600.
- nomisod creates the directory with mode 0700 if it does not exist. An existing directory keeps its mode, so make sure only the server's user can read it.
- Use `dev` only on a development machine, never in production. nomisod logs a warning at start-up when `dev` is used with a public URL that is not on this machine.

### disabled

No email is sent. Sign-in still creates a code and still checks every typed code and link. The code reaches nobody, so nobody can sign in, and there is no way around it.

Use `disabled` for a restore drill, or for a server that must not send mail.
