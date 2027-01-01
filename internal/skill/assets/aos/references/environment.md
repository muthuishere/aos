# Environment variables and PATH that stay set

Use `aos env` instead of editing `.zshrc`, calling `setx` or writing to the registry.
The same commands work on macOS, Windows and Linux, with no screen needed.

## Variables

```bash
aos env set JAVA_HOME=/opt/jdk21     # for this user; also: set NAME VALUE, or NAME --stdin
aos env get JAVA_HOME [--json]       # the stored value: the user's, else the global one
aos env list [--global] [--json]     # both scopes
aos env remove JAVA_HOME             # exit 3 when it is not set
```

## PATH, one folder at a time

```bash
aos env path add /opt/jdk21/bin      # at the end of PATH; twice changes nothing
aos env path list [--json]           # the stored folders; on macOS and Linux those added with aos
aos env path list --all [--json]     # the whole PATH in search order: user, global or other
aos env path remove /opt/jdk21/bin
```

`env set PATH=...` is refused, so that PATH cannot be wiped. `remove` takes out only
stored folders; one marked `other` comes from the person's own shell files or the system.

"Command not found" after an install: `aos env path list --all`. The folder is not there:
add it. It says `not in this terminal yet`: reload the shell, that is all that is missing.

## Load a change into an open shell

```bash
eval "$(aos shell reload)"     # the shell you are in: sh, bash, zsh, Git Bash
aos shell reload               # for the person: a fresh shell in their window, exit goes back
```

Use the `eval` form yourself. It sets new values, and takes out what was removed with aos.
On Windows, Command Prompt has only the second form, and PowerShell needs a new tab.
If each of your commands runs in a new shell, run it in the same command:
`eval "$(aos shell reload)"; mvn test`.

## For everyone on the machine

```bash
sudo aos env set JAVA_HOME=/opt/jdk21 --global
sudo aos env path add /opt/jdk21/bin --global
```

- Ask the person first: it changes every account. Use it only when they want that.
- It needs sudo, or on Windows a terminal run as administrator. Exit 6 means the rights
  are missing and nothing changed: give the person the command to run. Do not set it
  for the user instead without saying so.
- `sudo` without `--global` is refused.
- When both are set, the user's value wins. PATH is joined from both.

## Easy to get wrong

- **Your own shell keeps the old value**, and so does every open program, until you
  reload the shell or the app is restarted.
- **Never store a password, token or key.** Values are plain text. `env list` can show
  secrets that the person stored: use `env get NAME` when you need one value.
- macOS: apps opened from the Dock get variables, but not PATH folders.
- Linux: cron jobs, systemd units and a plain `bash -c` see neither. Set it in the job
  or the unit. Desktop apps see it after the next login.
- fish is not supported.
- Inside WSL it changes WSL; `aos.exe env set ...` changes Windows. Over SSH: the server.
