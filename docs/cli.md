# The nomiso CLI on macOS and Linux

`nomiso` captures Claude Code and Codex sessions from opted-in repositories, summarises them on your computer and uploads the entries (PRD section 11). It runs on macOS and Linux. This page lists what differs between the two.

## Supported systems

| | macOS | Linux | Windows |
|---|---|---|---|
| `login`, `whoami`, `logout` | yes | yes | no |
| `hook install` / `uninstall`, `capture`, `pause` / `resume` | yes | yes | no |
| `flush`, `doctor` | yes | yes | no |
| `schedule install` / `uninstall` | launchd | systemd user timer, or a crontab line you add | no |
| Where the tokens are kept | Keychain | file, mode 0600 | no |

Per-repository opt-in, `pause` / `resume` and the `--review` / `--share` modes work the same way on both systems.

## Credentials

**macOS.** `nomiso login` keeps the tokens in the login Keychain. The item has service `nomiso` and account `credentials`. To use a file instead, set `NOMISO_CREDENTIALS=file`.

**Linux.** The tokens are kept in `$XDG_CONFIG_HOME/nomiso/credentials.json`. Without `XDG_CONFIG_HOME` that is `~/.config/nomiso/credentials.json`.

- The directory is mode 0700 and the file is 0600. `nomiso login` says where it saved them.
- nomiso refuses to read the file if other users can read it, and tells you to run `chmod 600` on it.
- Anyone who can act as your user, or as root, can read the file. Use disk encryption on a laptop.
- `NOMISO_CREDENTIALS=keychain` is an error on Linux.

The Linux desktop keyring (libsecret, `secret-tool`) is not used. It needs a desktop session with an unlocked keyring, which servers reached over SSH do not have. The scheduled flush may not have one either.

## The schedule

`nomiso schedule install [--every 15m]` runs `nomiso flush` on a schedule. It runs the link `~/.local/state/nomiso/bin/nomiso`, with the PATH and the `XDG_*`, `NOMISO_CREDENTIALS` and `CLAUDE_CONFIG_DIR` values of the terminal you ran it from. Run it from a terminal where `claude` is found.

**macOS.** A launchd agent, `~/Library/LaunchAgents/local.nomiso.flush.plist`. It runs every 15 minutes and at login. Its output goes to `~/.local/state/nomiso/launchd.log`.

**Linux.** Two systemd user units in `~/.config/systemd/user/` (or `$XDG_CONFIG_HOME/systemd/user/`): `nomiso-flush.service` and `nomiso-flush.timer`. The timer runs the service:

- once when you install it,
- 1 minute after the user's service manager starts, which is usually at login,
- then every 15 minutes.

Its output goes to `~/.local/state/nomiso/schedule.log`. Check it with `systemctl --user list-timers nomiso-flush.timer`. The units were checked with `systemd-analyze verify` on systemd 255 (Ubuntu 24.04) only; older systemd versions are untested.

By default systemd runs your user units only while you are logged in. To keep flushing after you log out, and to start at boot, run `loginctl enable-linger` once.

**Linux without a systemd user manager.** This covers containers, WSL without systemd, and some SSH-only servers. `nomiso schedule install` writes nothing. It prints a crontab line instead; add that line with `crontab -e`. `nomiso doctor` cannot see cron jobs:

- if there is no `systemctl` at all, it shows a warning about the schedule,
- if `systemctl` exists but has no user manager, it reports `No systemd timer` as a failure, which you can ignore while cron runs flush.

## Unsupported environments

- **Windows.** Every command except `version` and `help` stops with "windows is not supported". `nomiso capture` still exits 0, so a hook never fails, but it does nothing useful. WSL 2 counts as Linux, but nobody has tested it.
- **Other Unix systems** (FreeBSD and others) are not supported.
- **Signing in without a browser on the same computer.** `nomiso login` waits for the sign-in on a random port of 127.0.0.1 on the computer where it runs. Over SSH, or on a computer without a browser, sign-in does not work yet. If `xdg-open` is missing, `nomiso login` prints the address; open it in a browser on that same computer.
- **A state directory whose path has `%`, quotes, a backslash or a control character** cannot go in a systemd unit. On Linux, `schedule install` refuses it; set `XDG_STATE_HOME` to a plainer path.

## Uninstall

The same on both systems:

1. `nomiso schedule uninstall`. If you added a crontab line instead, delete it with `crontab -e`.
2. `nomiso hook uninstall --repo PATH` for each opted-in repository. `nomiso doctor` lists them.
3. `nomiso logout`
4. Optional: delete the local files: `rm -rf ~/.local/state/nomiso ~/.config/nomiso`. This deletes captures that were not uploaded yet.
5. Delete the binary: `rm "$(go env GOPATH)/bin/nomiso"`.
