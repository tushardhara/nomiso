# The nomiso CLI

The `nomiso` CLI shares what you learn in Claude Code and Codex sessions. It works only in repositories you opt in. It runs on macOS and Linux.

## How it works

1. A hook in each opted-in repository saves the session on your computer.
2. Every 15 minutes, `nomiso flush` picks up sessions that have been idle for 30 minutes. It removes secrets from their text.
3. Your summariser turns it into entries. By default this is `claude -p`, Claude Code under your own login.
4. `nomiso` removes secrets again and uploads the entries to your Nōmiso server.

Your summariser's provider receives the redacted session text. The Nōmiso server receives only the entries.

## What you need

- macOS or Linux.
- Go 1.26 or newer, to install the CLI. There are no release binaries yet.
- A Nōmiso server and an account on it. The CLI accepts a local `http://localhost:8080` address. That path has not been tested end to end.
- Claude Code (`claude`) on your `PATH`, for the default summariser.

## Set it up

1. Install the CLI:

   ```sh
   go install github.com/tushardhara/nomiso/cmd/nomiso@latest
   ```

2. Sign in. Your browser opens on the server's sign-in page.

   ```sh
   nomiso login --server https://nomiso.example.com
   ```

3. Opt in a repository. Run this in the repository:

   ```sh
   nomiso hook install --repo .
   ```

   Entries are shared at once by default. Add `--review` to keep them as drafts that only you see until you share them on My page.

4. Run the upload on a schedule. Run this from a terminal where `claude` is found:

   ```sh
   nomiso schedule install
   ```

5. Check everything:

   ```sh
   nomiso doctor
   ```

   Each failing line says how to fix it.

## Check that capture works

1. Work in the opted-in repository with Claude Code or Codex, then end the session.
2. Upload now instead of waiting: `nomiso flush --now`.
3. Open My page on the Nōmiso server. Your new entries are listed there.

## Pause or opt out

- Stop capture for a while: `nomiso pause --for 2h`. Start again with `nomiso resume`.
- Opt a repository out: `nomiso hook uninstall --repo PATH`. This removes exactly what `hook install` added.
- To change or withdraw an entry already shared, ask your assistant to correct or delete it, or use My page.

## Remove the CLI

1. `nomiso schedule uninstall`. If you added a crontab line instead, delete it with `crontab -e`.
2. `nomiso hook uninstall --repo PATH` for each opted-in repository. `nomiso doctor` lists them.
3. `nomiso logout`
4. Optional: delete the local files with `rm -rf ~/.local/state/nomiso ~/.config/nomiso`. This also deletes sessions that were not uploaded yet.
5. Delete the binary: `rm "$(go env GOPATH)/bin/nomiso"`.

## macOS and Linux differences

| | macOS | Linux |
|---|---|---|
| Where tokens are kept | Keychain | A file, mode 0600 |
| The schedule | launchd | systemd user timer, or a crontab line you add |

Everything else works the same way: opt-in per repository, `pause` and `resume`, and the `--review` and `--share` modes.

### Credentials

On macOS, tokens are kept in the login Keychain, under service `nomiso` and account `credentials`. To use a file instead, set `NOMISO_CREDENTIALS=file`.

On Linux, tokens are kept in `$XDG_CONFIG_HOME/nomiso/credentials.json`. Without `XDG_CONFIG_HOME`, that is `~/.config/nomiso/credentials.json`.

- The folder is mode 0700 and the file is 0600. `nomiso login` says where it saved them.
- nomiso refuses to read the file if other users can read it. It tells you to run `chmod 600` on it.
- Anyone who can act as your user, or as root, can read the file. Use disk encryption on a laptop.
- `NOMISO_CREDENTIALS=keychain` is an error on Linux.

The Linux desktop keyring (libsecret, `secret-tool`) is not used. It needs a desktop session with an unlocked keyring. Servers reached over SSH do not have one, and the scheduled flush may not either.

### The schedule

`nomiso schedule install [--every 15m]` runs `nomiso flush` on a schedule. It runs the link `~/.local/state/nomiso/bin/nomiso`, with the `PATH` and the `XDG_*`, `NOMISO_CREDENTIALS` and `CLAUDE_CONFIG_DIR` values of the terminal you ran it from.

On macOS, it is a launchd agent, `~/Library/LaunchAgents/local.nomiso.flush.plist`. It runs every 15 minutes and at login. Its output goes to `~/.local/state/nomiso/launchd.log`.

On Linux, it is two systemd user units in `~/.config/systemd/user/` (or `$XDG_CONFIG_HOME/systemd/user/`): `nomiso-flush.service` and `nomiso-flush.timer`. The timer runs the service:

- once when you install it,
- 1 minute after your user's service manager starts, usually at login,
- then every 15 minutes.

Its output goes to `~/.local/state/nomiso/schedule.log`. Check it with `systemctl --user list-timers nomiso-flush.timer`. The units were checked with `systemd-analyze verify` on systemd 255 (Ubuntu 24.04) only. Older systemd versions are untested.

By default, systemd runs your user units only while you are logged in. To keep flushing after you log out, and to start at boot, run `loginctl enable-linger` once.

Some Linux systems have no systemd user manager: containers, WSL without systemd, and some SSH-only servers. There, `nomiso schedule install` writes nothing. It prints a crontab line instead. Add that line with `crontab -e`. `nomiso doctor` cannot see cron jobs:

- If there is no `systemctl` at all, it shows a warning about the schedule.
- If `systemctl` exists but has no user manager, it reports `No systemd timer` as a failure. You can ignore that while cron runs flush.

## Not supported

- Windows. Every command except `version` and `help` stops with "windows is not supported". `nomiso capture` still exits 0, so a hook never fails, but it does nothing. WSL 2 counts as Linux, but nobody has tested it.
- Other Unix systems, such as FreeBSD.
- Signing in without a browser on the same computer. `nomiso login` waits on a random port of 127.0.0.1 on the computer where it runs. So over SSH, or without a browser, sign-in does not work yet. If `xdg-open` is missing, `nomiso login` prints the address. Open it in a browser on that same computer.
- A state folder whose path has `%`, quotes, a backslash or a control character. It cannot go in a systemd unit, so on Linux `schedule install` refuses it. Set `XDG_STATE_HOME` to a plainer path.
