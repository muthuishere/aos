# ADR 0012: `aos env`, environment variables that stay set

- Status: **Accepted** (owner, issue #170, 2027-01-01)
- Date: 2027-01-01

## Context

Setting a variable for good is a different job on every system: the registry on
Windows, shell startup files on Linux, both shell files and launchd on macOS.
`setx` cuts values at 1,024 characters, and a hand-edited `.zshrc` is not seen
by apps. Agents get it wrong, and one wrong PATH write breaks a machine.

## Decision

```
aos env set NAME=VALUE | NAME VALUE | NAME --stdin   [--global]
aos env get NAME       [--global] [--json]
aos env list           [--global] [--json]
aos env remove NAME    [--global]                    (unset is the same)
aos env path add|remove FOLDER  [--global]
aos shell reload       | eval "$(aos shell reload)"
aos env path list      [--all | --global] [--json]
```

- The current user is the default. `--global` is everyone on the machine and
  needs root or an administrator. Without the rights it exits 6 and changes
  nothing; it never falls back to the user. `sudo` without `--global` is
  refused, because it would set the variable for root.
- `get` and `list` report what is stored, not what aos was started with. The
  user's value wins over the global one; PATH is the exception, both are joined.
- `set` and `remove` refuse PATH. It changes one folder at a time.
- Values are plain text. Names a login or a shell owns (`HOME`, `UID`, ...) and
  values with line breaks are refused. `set` never prints the value.

### macOS and Linux: one file per scope

aos owns `~/.config/aos/env.sh` (mode 0600) and `/etc/aos/env.sh`. One marked
line in the shells' own startup files loads it. aos reads back only what it
wrote; a hand edit is an error that names the line. Removing the last entry
removes the file and the line.

| | user | global |
|---|---|---|
| zsh | `~/.zshenv` | `/etc/zshenv`, or `/etc/zsh/zshenv` where `/etc/zsh` exists |
| login shells | `.profile`, and the first of `.bash_profile`, `.bash_login` that exists | `/etc/profile` (macOS), `/etc/profile.d/aos-env.sh` (Linux) |
| bash terminal (Linux) | `~/.bashrc` | `/etc/bash.bashrc` or `/etc/bashrc` |

zsh reads `.zshenv` for every script. A plain `export` there would undo
`JAVA_HOME=/other zsh build.zsh`, so the file sets its variables once per
version of itself (`AOS_ENV_USER`, `AOS_ENV_GLOBAL` hold the version) and
nested shells keep what they were given. PATH folders are checked every time,
because a login shell may start PATH over.

### An open terminal: `aos shell reload`

A program cannot change the shell that started it. With a person at the
terminal the command becomes a fresh shell with the stored values; when its
output is read, it prints code for `eval`. The shell carries the names and
folders it got from aos (`AOS_ENV_*`), so a reload also takes out what was
removed. On Windows the fresh shell is Command Prompt and `eval` is for Git
Bash. PowerShell is refused with a reason: aos does not start or script it.

### Windows: the registry

`HKCU\Environment` and `HKLM\SYSTEM\CurrentControlSet\Control\Session
Manager\Environment`, through `golang.org/x/sys/windows/registry`, then
`WM_SETTINGCHANGE` so that Explorer hands the new values to what it starts next.
A value keeps its type; `%NAME%` parts of other PATH entries are not touched.

## Platforms and host (required)

1. **macOS:** the files above for terminals. For apps, `launchctl setenv` now and
   a LaunchAgent at each login (`~/Library/LaunchAgents` or
   `/Library/LaunchAgents`, `com.muthuishere.aos.env[.global]`). It needs no aos
   binary and always applies global, then user, so the order of the two agents
   does not matter.
   **Windows:** the registry, no PowerShell, no `setx`.
   **Linux:** the files above. Desktop apps get the values from the login shell
   of the session, so after the next login.
2. **Host side:** `local`. The variables belong to the machine whose programs read
   them, like `pkg` and `service`. Over SSH that is the server.
3. **From WSL:** `aos env set` changes WSL. `aos.exe env set NAME=VALUE`, run from
   WSL, changes Windows.

## Spike and test results (2027-01-01)

| question | result |
|---|---|
| Does `launchctl setenv` reach apps? | Yes, on macOS 26.4, with quotes, `$` and spaces intact. `open` passes its own environment to the app, so the test has to start it with an empty one |
| Does it work for PATH? | Yes, but launchd has no PATH of its own, so setting it replaces the system default for every app. aos leaves PATH to the terminals |
| Apps reopened at login before the agent ran | Not tried |
| Shells | zsh, bash, sh and dash load the file the same way, also with `set -eu`. fish is not supported: it reads none of these files. Neither does a plain `bash -c`, so cron jobs, systemd units and scripts started by them do not see the variables on Linux (checked) |
| macOS user scope | `test/env` passes: zsh, bash, sh, an app; startup files identical afterwards |
| Linux, both scopes | `test/env -global -path` passes on Ubuntu 22.04 as root, as a person and with sudo; a second account sees only the global value |
| Windows user scope | `test/env` passes on Windows 11: a new program and `cmd`; both registry keys identical afterwards |
| macOS and Windows `--global`, the real Windows PATH | `test/env` passes on GitHub's runners; on macOS launchd has the global value too |
| WSL, both scopes, and `aos.exe` from inside it | Passes on a GitHub Windows runner with Ubuntu 24.04; `aos.exe` changed Windows and not WSL |

`sudo` keeps the person's HOME on macOS, so aos under sudo installs no skill and
leaves its activity log owned by the person.

Not tried: a restart or a new login on any system, Linux desktop apps, Fedora
and Arch. The fresh Command Prompt was not run with a person at it.

## Consequences

- One command that an agent can run safely on all three systems.
- Three startup files on Linux hold one line of ours while something is set.
- Programs that are already open keep the old value. Every change says so.
- A value set later in the person's own `.zshrc` still wins over ours.

## Alternatives considered

- **`setx`:** cuts at 1,024 characters and would merge both PATHs into one.
- **`/etc/environment`, `environment.d`:** Linux only, no shell on macOS reads them.
- **`/etc/paths.d`:** macOS login shells only, and only for everyone.
- **Editing `export` lines in the person's files:** aos would have to parse shell.
- **Asking for the password (UAC, sudo) ourselves:** an agent must not raise its
  own rights; the person runs the command as an administrator.
