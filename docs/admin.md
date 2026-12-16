# Manage people

Nōmiso has no sign-up page and no passwords. People get in two ways:

- An admin invites them from the web page `/admin`.
- Someone with a shell on the server adds them with `nomisod admin`.

Everyone signs in with a one-time code sent to their email address.

In the commands below, put `docker compose exec nomisod` in front when Nōmiso runs in Docker. `-db FILE` picks the database. It defaults to `$NOMISO_DB`.

## Add the first admin

After the server's first start, run this on the server:

```sh
nomisod admin bootstrap NAME EMAIL
```

- NAME is a short name shown on that person's entries: a-z, 0-9 and `-`, starting with a letter.
- EMAIL is the address they sign in with.

The command prints the sign-in and admin addresses. Until someone is added, `/signin` shows this command as a hint.

`bootstrap` works only while there is no admin. After that it refuses, so nobody can use it to add an admin later. Shell access to the server is what proves you may run it. Nothing about it is open to the network.

Installed before admins existed? People added then are not admins. Make one of them an admin:

```sh
nomisod admin person admin NAME
```

## The admin page

Admins see an **Admin** link in the page header. Anyone else gets "404 page not found" at `/admin`. The page has three parts:

1. Settings: organization name and work context, profile, time zone, public URL, capture mode, and whether email is set up. These come from the server's environment (`NOMISO_ORG_NAME`, `NOMISO_ORG_CONTEXT`, `NOMISO_PROFILE`, `NOMISO_TIMEZONE`, `NOMISO_PUBLIC_URL`, `NOMISO_CAPTURE_MODE`). To change one, change it there and restart nomisod. The page shows no secrets. It also counts enabled people against `NOMISO_MAX_PEOPLE`, if set.
2. People: each person's role (admin or member), status and when they were last seen. Buttons invite again, disable or enable, and make or stop being an admin.
3. Invite a teammate: a short name and an email address.

## Invite a teammate

An invitation adds the person with the status **invited** and emails them. The email names your organization and links to `PUBLIC_URL/signin`. It holds no password, token or code.

- It works for 7 days, for their first sign-in only.
- They sign in like everyone else, with a code emailed to that address.
- The first sign-in uses up the invitation, and they become **active**.
- After 7 days unused, it shows as **expired**. Sign-in then fails after the code with "Your invitation to Nōmiso has expired". Press **Invite again** to send a new one for another 7 days.

If the email cannot be sent, for example because mail is not set up, the person is still added as invited. The page says so. Fix the mail settings, then press **Invite again**.

Limits:

- An admin can send at most 20 invitations an hour, counting repeats.
- Each address gets at most 5 code emails an hour.
- There is a daily limit on wrong codes and a server-wide hourly cap.

## Disable or enable someone

**Disable** stops a person signing in. It also revokes, at once, every web session, CLI token and Claude or ChatGPT connection they hold. Their shared entries stay.

**Enable** lets them sign in again. Their old sessions and tokens stay revoked, so they sign in afresh.

From the server: `nomisod admin person disable NAME` and `nomisod admin person enable NAME`.

Nobody can disable themselves from the admin page. Nobody can disable, or stop being, the last working admin. Make someone else an admin first. An admin who has not signed in from their invitation yet does not count.

## Limit the number of people

`NOMISO_MAX_PEOPLE` caps how many people are enabled at once, unused invitations included. Empty means no limit. The cloud kit sets 5 ([cloud.md](cloud.md)).

At the limit, `bootstrap`, `person add`, an invitation and enabling someone are refused with a message. Disabling someone, or an unused invitation, frees a place.

## What admins can and cannot do

The admin role is only for running the installation: inviting, disabling and enabling people, granting the role and seeing the settings.

It gives no extra rights over research:

- An admin cannot change, correct or withdraw anyone else's entries. Only the author can.
- An admin cannot see anyone's drafts.
- Everything shared is visible to everyone on the team, admins included.

## Audit log

Every admin action writes a row to the `audit` table. It records who acted (the admin, or the server shell), what they did and the person's short name. No addresses, tokens or codes are written there.

The actions are `person.bootstrap`, `person.add`, `person.invite`, `person.reinvite`, `person.join` (an invitee's first sign-in), `person.disable`, `person.enable`, `person.admin` and `person.unadmin`.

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
