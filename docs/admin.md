# Admins, invitations and people

Nōmiso has no sign-up page. People get in in one of two ways: someone with a
shell on the server adds them with `nomisod admin`, or an admin invites them
from the web page `/admin`. Sign-in is always by a one-time code emailed to
the person's address; there are no passwords.

In the commands below, prefix `docker compose exec nomisod` when nomisod runs
in Docker (docs/DEPLOY.md). `-db FILE` picks the database; it defaults to
`$NOMISO_DB`.

## The first admin

On a new installation, after the server's first start, run on the server:

```sh
nomisod admin bootstrap NAME EMAIL
```

NAME is a short name, shown on that person's entries (a-z, 0-9 and -,
starting with a letter). EMAIL is the address they sign in with. The command
prints the sign-in and admin URLs. Until someone is registered, `/signin`
shows this command as a hint.

`bootstrap` works only while the installation has no admin. After that it
refuses, so it cannot be used again to add an admin by the back door. Shell
access to the server is what authenticates it; nothing about it is exposed
on the network.

### Installations from before admins existed

People who were registered before this version are not admins. Make one of
them an admin on the server:

```sh
nomisod admin person admin NAME
```

## The admin page

Admins see an **Admin** link in the page header. `/admin` shows:

1. **Settings**: organization name and work context, profile, time zone,
   public URL, capture mode, and whether email is configured. These come
   from the server's environment (`NOMISO_ORG_NAME`, `NOMISO_ORG_CONTEXT`,
   `NOMISO_PROFILE`, `NOMISO_TIMEZONE`, `NOMISO_PUBLIC_URL`,
   `NOMISO_CAPTURE_MODE`). Change them there and restart nomisod. The page
   shows no secrets. It also counts the enabled people against
   `NOMISO_MAX_PEOPLE`, if set (see "Limit of people" below).
2. **People**: each person's role (admin or member), status, and when they
   were last seen, with buttons to invite again, disable or enable, and make
   or stop being an admin.
3. **Invite a teammate**: a short name and an email address.

Anyone who is not an admin gets "404 page not found" at `/admin`.

## Limit of people

`NOMISO_MAX_PEOPLE` (empty: no limit; the hosted cloud sets 5, see
[cloud.md](cloud.md)) caps the people enabled at once, invitations not yet
used included. `bootstrap`, `person add`, an invitation at `/admin` and
enabling someone again are refused at the limit with a message saying so.
Disabling someone, an unused invitation too, frees a place.

## Invitations

An invitation:

- adds the person with the status **invited**, and emails them. The email
  names the organization and links to `PUBLIC_URL/signin`. It holds no
  password, token or code;
- works for **7 days**, for their **first sign-in only**. They sign in like
  everyone else, with a code emailed to that address. The first sign-in uses
  the invitation up, and they become **active**;
- after 7 days unused, shows as **expired**. A sign-in then fails after the
  code with "Your invitation to Nōmiso has expired"; nothing is issued.
  Press **Invite again** to send a fresh invitation for another 7 days.

An admin can send at most 20 invitations an hour, counting first invitations
and repeats. The sign-in limits apply as for everyone: 5 code emails an hour
per address, a daily limit on wrong codes, and a server-wide hourly cap.

Until they first sign in, invited people get no digest or correction emails,
and the digest's capture status leaves them out: they have not yet shown that
they own the address.

If the invitation email cannot be sent (for example, email is not
configured), the person is still added as invited and the page says so. Fix
the email settings and press **Invite again**.

## Disabling

**Disable** stops a person signing in and at once revokes every web session,
CLI token and Claude or ChatGPT connection they hold. Their shared entries
stay. **Enable** lets them sign in again; their old sessions and tokens stay
revoked, so they sign in afresh.

From the server: `nomisod admin person disable NAME` and
`nomisod admin person enable NAME`.

Nobody can disable themselves from the admin page. Nobody, on the page or
the server, can disable or stop being an admin if that would leave no
working admin. Make someone else an admin first. (An admin who has not yet
signed in from an invitation does not count.)

## What the admin role is, and is not

The admin role is only for running the installation: inviting, disabling
and enabling people, granting the role, and seeing the settings. It gives no
extra rights over research content:

- an admin cannot change, correct or withdraw anyone else's entries. Only
  the author can, as for everyone;
- an admin cannot see anyone's drafts;
- everything shared is visible to everyone on the team, admins included, as
  before.

## Audit

Every admin action writes a row to the `audit` table: who acted (the admin's
id, or the server shell), what they did (`person.bootstrap`, `person.add`,
`person.invite`, `person.reinvite`, `person.join` at an invitee's first
sign-in, `person.disable`, `person.enable`, `person.admin`,
`person.unadmin`) and the person's short name. No addresses, tokens or codes
are written there.

## Server commands

```text
nomisod admin bootstrap NAME EMAIL   the first admin; only while there is none
nomisod admin person add NAME EMAIL  add someone directly, active at once
nomisod admin person list            everyone, with role and status
nomisod admin person admin NAME      make them an admin
nomisod admin person unadmin NAME    stop them being an admin
nomisod admin person disable NAME    stop sign-in, revoke every token and session
nomisod admin person enable NAME     allow sign-in again
```
