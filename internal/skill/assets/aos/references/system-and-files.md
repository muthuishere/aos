# System, files, processes and the rest of the machine

Contents:

- Destructive: ask the person first
- Files
- Clipboard
- Running commands
- Processes and services
- Packages
- Hardware and state
- The tool itself

None of these need a display unless marked, so they work the same over `ssh`
on a headless server. Every one has `--help`; trust it over memory.

## Destructive: ask the person first

These change or end things the person cares about. Say what will happen and
get a yes before running them, every time, even if a similar one was approved
earlier:

| command | what it does |
|---|---|
| `system restart` · `system shutdown` | reboots / powers off the machine — your session dies with it |
| `trash empty --yes` | permanently deletes everything in the Trash / Recycle Bin; without `--yes` it refuses away from a terminal |
| `system logout` | logs the user out, closing their apps (unsaved work is lost) |
| `system sleep` · `system lock` | less harmful, but still takes the screen away from the person |
| `process kill <pid\|name> [--force]` · `process kill --port=<n>` | ends a process (or every process listening on the port); `--force` skips the graceful signal |
| `file delete <path> [--recursive]` | no trash, no undo |
| `pkg remove <pkg...>` · `pkg upgrade` | changes installed software machine-wide |
| `env set` / `env remove` / `env path` with `--global` | changes it for every user of the machine |
| `service remove <name>` | stops a service and deletes its definition |
| `file write` / `file move` onto an existing path | overwrites it |

`process kill Calculator` by name refuses when more than one process matches;
use `process find Calculator` and kill by pid. `file delete` refuses `/`,
`$HOME` and system directories on purpose.

## Files

```bash
aos file read main.go --lines=10:40     # print a range
aos file write notes.txt "first line"   # or: cat in.txt | aos file write out.txt
aos file append log.txt "done"
aos file list ~/Downloads --json        # --all includes dotfiles
aos file stat go.mod --json             # size, mode, modified
aos file recent --app=textedit --limit=5 [--json]   # recently opened docs, newest first (the person's desktop)
aos file search invoice --limit=10      # by name, substring; globs too: "*.pdf"
aos file search notes --root=~/Documents --kind=dir --json
```

`aos file search` asks the OS index first and says which engine answered
(`"source"` in JSON, a stderr summary otherwise): macOS `mdfind`; Linux
`plocate`/`locate`, then `fd`; Windows Everything's `es.exe` when on PATH.
An index that is missing or answers nothing falls back to a parallel walk
(`--engine=walk`; default root is home; skips node_modules, .git,
$Recycle.Bin, Windows\WinSxS; stops at `--limit`, default 50).
`--engine=auto|everything|index|walk` forces one.

```bash
aos file mkdir ~/.config/aos/layouts    # with parents
aos file copy a.txt b.txt
aos file move old.txt new.txt
aos file delete /tmp/scratch --recursive
aos open .                              # default handler (display); also URLs
```

### Serving a directory

```bash
aos serve files ./dist                  # read-only, listings on, 127.0.0.1, free port; prints the URL
aos serve files ~/share --lan --for=10m # LAN address + random token in the path; exits 0 after 10m
aos serve files . --port=8000 --json    # one JSON line per request
aos service create share --now -- aos serve files ~/share --lan --port=8080   # keep it alive
```

Foreground; stop with Ctrl-C or `--for`. Without the token a `--lan` request
gets 404. Symlinks that leave the directory and dotfiles are never served
(`--hidden` shows dotfiles). GET/HEAD only.

## Clipboard

```bash
echo hello | aos clipboard copy         # or: aos clipboard copy "some text"
aos clipboard paste > note.txt
```

The clipboard is the person's. Copying over it loses what they had; paste it
first if you will need to restore it.

### Clipboard history

No OS keeps a usable clipboard history, so aos records its own, opt-in. Only
what the recorder saw while it ran is in the history.

```bash
aos clipboard history start             # detached recorder (ask the person first)
aos clipboard history status            # running? how many entries (--json)
aos clipboard history --limit=5 --json  # newest first: [{n, at, text}]
aos clipboard history get 2             # print entry 2 (1 is the newest)
aos clipboard history restore 2         # put entry 2 back on the clipboard
aos clipboard history stop              # stop recording; the history is kept
aos clipboard history clear             # delete the history
```

Text only, stored as JSON Lines (mode 0600) under the aos config dir. It keeps
200 entries for 7 days, skips consecutive duplicates and texts over 64 KB, and
skips items a password manager marks as concealed
(`org.nspasteboard.ConcealedType` on macOS, `ExcludeClipboardContentFromMonitorProcessing`
on Windows, `x-kde-passwordManagerHint` on Linux). The history holds whatever
the person copied: read it only for what the task needs.

## Running commands

```bash
aos exec capture -- git status          # JSON {stdout, stderr, exit}: best for agents
aos exec run git status                 # streams output live, exit code passes through
aos exec shell "git log --oneline | head -5"   # pipes, globs, builtins
```

`exec capture` and `exec run` run a program, not a shell; put `--` before the
child's flags. On a Linux box with a virtual display,
`aos headless run <cmd>` runs it against that display.

## Processes and services

```bash
aos process list --filter=chrome --json
aos process list --sort=mem --top=5   # what is eating memory (--sort=cpu|mem|name|pid)
aos process find node --json
aos process kill 4821                   # confirm first
aos process kill --port=8080            # whoever listens on 8080; confirm first

aos service create mcp --autostart --now -- aos serve mcp
aos service start mcp · aos service stop mcp
aos service status mcp                  # non-zero exit when not running
aos service list
aos service remove mcp                  # confirm first
```


## Packages

```bash
aos pkg manager            # homebrew, winget, apt, ...
aos pkg search ripgrep
aos pkg install ripgrep    # installs software: say so before doing it
aos pkg list
aos pkg refresh            # update the index
aos pkg upgrade            # everything; confirm first
aos pkg remove ripgrep     # confirm first
```

Environment variables and PATH folders that stay set: [environment](environment.md).

## Hardware and state

```bash
aos system info            # OS, host, hardware
aos battery status [--json] · aos battery percent    # 87; status adds health %, cycles, °C where reported
aos system thermal [--json]   # nominal|fair|serious|critical + sensors (macOS, Linux)
aos trash size [--json]    # items and bytes in the Trash / Recycle Bin
aos system load --json     # CPU busy % overall + per core, load averages (none on Windows)
aos system uptime          # up 9d 14h 8m (since …)
aos system memory --json   # total / used / available / free RAM, swap, pressure (macOS)
aos battery status · aos battery percent    # 87
aos battery present && echo laptop          # exit 1 on a desktop: not an error
aos power status           # ac | battery
aos bluetooth status · aos bluetooth list --json   # radio on? paired devices, connected first
aos bluetooth connect AirPods · aos bluetooth disconnect AirPods   # macOS + Linux; Windows exits 2
aos bluetooth on · aos bluetooth off   # Linux only (macOS/Windows exit 2); off drops keyboards, confirm first
aos focus status --json    # Do Not Disturb on? mode, until (macOS, GNOME; Windows exits 2)
aos focus on --for=1h · aos focus off   # GNOME only; macOS and Windows have no API, exit 2
aos disk list --json · aos disk usage [path]   # free / total per volume
aos disk eject /Volumes/USB   # removable only; refuses / and C:
aos disk top [path] [--depth=1] [--limit=20] [--timeout=5s] [--files] [--json]   # biggest folders; partial:true if cut short; tags trash/cache/downloads/docker/ios-backup/xcode-derived-data/node_modules with safe: yes|review|tool|no; read only
aos power awake --for=2h [--display]   # keep awake; `power awake off` / `power awake status`
aos network status · aos network ip · aos network wifi   # wifi exits 1 on ethernet
aos network public-ip [--json]   # as the internet sees it (Cloudflare trace)
aos network captive-portal [--json]  # online, portal <login url> or offline; exit 1 unless online
aos network speed [--max-mb 5] [--json]   # ping/jitter/down/up Mbps vs Cloudflare; ~5 MB down, 2 MB up
aos network vpn status · aos network vpn on "Work VPN" · aos network vpn off "Work VPN"   # system VPNs; confirm before on/off
aos network wifi on · aos network wifi off   # confirm before off: it drops the connection
printf '%s' "$PW" | aos network wifi join <ssid> --password-stdin   # never put a password on argv
aos network wifi-qr [--ssid=<name>] [--password] [--out=wifi.png] [--payload]   # join-by-camera QR; --password reads the saved key (macOS prompts: ask first)
aos network ports [3000] [--json]   # listening TCP ports → pid, process; exit 1 if the port is free
aos audio volume · aos audio volume 40 · aos audio volume +5
aos notify "Build finished" "all 212 tests green" [--sound]   # native notification to the person
aos audio mute toggle      # on | off | toggle; bare prints the state
aos media now --json       # track, artist, app, position; exit 1 when nothing plays
aos media play · aos media pause · aos media toggle · aos media next · aos media prev
aos audio devices --json   # outputs and inputs, * = default
aos audio output AirPods · aos audio input "MacBook Pro Microphone"   # switch by name/id; bare prints current
aos font list mono · aos font dirs
```

Changing volume or mute affects the person; only do it when asked (or when
setting up a recording, and say so).

## The tool itself

```bash
aos version
aos doctor [--json]        # each failed check comes with its fix
aos debug                  # diagnostic dump for a bug report
aos debug tools            # which helper tools are installed
aos completion zsh         # bash | zsh | fish
aos skill show             # print this skill; skill path shows where it installs
aos skill install · aos skill uninstall   # aos refreshes this skill by itself; AOS_NO_SKILL_AUTOINSTALL=1 stops that
aos update --check         # is there a newer aos? `aos update` installs it
aos webapp open https://app.slack.com   # URL in a chromeless app window (display)
```