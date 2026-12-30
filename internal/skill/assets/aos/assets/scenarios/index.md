# Scenarios: whole jobs, ready to run

Contents:

- One line (run it as it is, with your names in it)
- Programs (run with your input, or copy and change)
- The browser the person is signed in to

Find the job, change the names, run it. The commands and flags here are tested
with this version of aos, so there is no need to check them with `--help`, or to
read a program before you run it. The last column is for when you need more.

## One line

| the person wants | run | more |
|---|---|---|
| X when a program ends | `aos watch process --pid=4821 --exit && ./next.sh` | references/watch-and-observe.md |
| X when a call is over | `aos watch camera --until=free && ./upload.sh` | references/watch-and-observe.md |
| X when a page says so | `aos watch tab --url=ci.example.com --match="Deployed" --timeout=1h && aos tab focus --url=ci.example.com` | references/tabs.md |
| X when an app's window says so | `aos watch window --app=Docker --match="running" --timeout=10m && make up` | references/watch-and-observe.md |
| X when a disk is plugged in | `aos watch device --kind=volume --until=added && ./backup.sh` | references/watch-and-observe.md |
| X when they are back at the desk | `aos watch idle --active && aos notify "Tests" "212 green"` | references/watch-and-observe.md |
| save work at a low battery | `aos watch battery --below=20 && ./save-work.sh` | references/watch-and-observe.md |
| a sentence read aloud | `aos say "Dinner is ready" --voice=Daniel` (names: `aos say voices`) | references/speech.md |
| the machine kept awake | `aos power awake --for=2h` | references/system-and-files.md |
| a folder on the wifi for a while | `aos serve files ~/Shared --lan` | references/system-and-files.md |
| the screen on a phone | `aos remote share` | references/automation.md |
| a screenshot with a secret hidden | `aos capture screenshot --app=Terminal --cover-find=ghp_ --out=shot.png` | references/windows-and-layout.md |
| an app on one half of a monitor | `aos window move Chrome --zone=1A --monitor=2` | references/windows-and-layout.md |
| the desk as it was | `aos window save desk.json`, later `aos window arrange desk.json` | references/windows-and-layout.md |
| to be shown where to click | `aos draw --app=Safari --find="Buy now" --text="Click here" --detach`, then `aos draw stop` | references/draw.md |
| the end of the day | `aos window save today.json && aos audio mute on && aos system lock` | references/system-and-files.md |

## Programs

A step decides the next one, so these are small programs for `aos code run`. They
sit in this folder; give the full path. Input is JSON, the answer is JSON:

```bash
aos code run <this folder>/fill-form.js --input '{"app": "Contacts", "fields": {"Name": "Jane Doe"}}' --json
```

| program | does | input |
|---|---|---|
| [approve-and-run.js](approve-and-run.js) | asks with buttons, runs the command only on Allow | `command` (list), `title`, `timeout` |
| [tell-when-done.js](tell-when-done.js) | runs a long command, then notifies and speaks | `command` (list), `name`, `speak` |
| [fill-form.js](fill-form.js) | fills a desktop app's fields by label, focus untouched | `app`, `fields`, `submit` |
| [guided-tour.js](guided-tour.js) | explains an app: a bubble and a voice per control | `app`, `steps: [{find, say}]` |
| [record-demo.js](record-demo.js) | records a narrated demo; **ask first** | `app`, `monitor`, `out`, `steps: [{say, click, type}]` |
| [call-setup.js](call-setup.js) | two apps side by side, volume set, old layout saved | `left`, `right`, `monitor`, `volume`, `save` |
| [machine-health.js](machine-health.js) | battery, disk and busiest programs in one read | `top` |

Nothing fits exactly? Copy the nearest one, change it, `aos code check` it, run
it. How such programs work: references/code.md.

## The browser the person is signed in to

These need the aos extension, which the person loads once in each profile
(references/browser-ext.md). One server on this machine talks to all of them:
the first command starts it, and every browser with the extension connects by
itself: in seconds, or up to a minute after a long pause. Nobody starts, stops or
picks a port. Each profile has a name like `chrome-work` for `--instance`.

| the job | run |
|---|---|
| run a script in an open page, whichever profile has it | `aos browser-ext exec 'document.title' --tab=github.com` |
| see every tab of every profile | `aos browser-ext tabs` |
| read data from the page's own API, with their login | `aos browser-ext exec 'return (await fetch("/api/me")).json()' --tab=example.com` |
| tables, links or form fields as JSON | `aos browser-ext exec --recipe=tables --tab=example.com` |
| X when something changes in a page | `aos browser-ext listen --recipe=changes --input='{"selector": "#status"}' --tab=example.com --count=1 && ./next.sh` |
| the same script in **all** profiles | [browser-all-profiles.js](browser-all-profiles.js): `tab`, `script` |
| collect something from many pages | [browser-scrape.js](browser-scrape.js): `urls`, `script`, `waitFor`, `profile` |

Two tabs match, in one profile or in two: exit 4 with a list, nothing ran. Pass
the `--tab` id and the `--instance` it prints.
