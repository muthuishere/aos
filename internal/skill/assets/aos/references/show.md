# Ask the person at the screen: `aos show notice`

A card with up to four buttons. The command waits and prints what the person
pressed. macOS and Windows; from WSL the card is on the Windows desktop. Not on
Linux and not over SSH. It blocks, so it is not in the MCP tool list: run it
from a shell.

```bash
aos show notice "Agent wants to run this" --code="docker image prune --force" \
  --button=block=Block --button=allow="Allow once" --warn=block --default=allow \
  --needs-all=allow --timeout=60
```

## Read the answer

| printed | exit | means |
|---|---|---|
| the button's ID, e.g. `allow` | 0 | they pressed it; **every** button exits 0, `block` too |
| `timeout` | 3 | nobody pressed in time |
| `closed` | 3 | they pressed Esc |
| nothing | 1 | it was not shown; the reason is on stderr |

Compare the printed word with the one ID that means yes. Exit 0 alone is not a
yes, and neither is `timeout` or `closed`.

```bash
answer=$(aos show notice "Delete the old build?" --button=no=Keep --button=yes=Delete --timeout=60)
if [ "$answer" = yes ]; then rm -r build; fi
```

- **Never press the button yourself** (`mouse click`, `key press`): the answer is
  the person's.
- Always give `--timeout` when nobody may be there.
- Put the exact command in `--code`, not a summary. Hidden characters are
  written out as `\u{...}`.
- `--needs-all=<id>` on the button that means yes: it is left out when the text
  is too long to show whole, and is off for the first second.

## Options

| flag | |
|---|---|
| `--button=<id>=<text>` | up to four, in this order; text up to 30 characters; `timeout`, `closed` and `any` cannot be IDs |
| `--default=<id>` | drawn filled; it is never pressed by itself |
| `--warn=<id>` | drawn in a warning colour |
| `--timeout=60` | seconds, or `90s`, `5m`; without a button it is required |
| `--position=` | `top-right`, `top-left`, `bottom-right`, `bottom-left`, `center` |
| `--badge=A` | one or two letters in a coloured square |
| `--json` | `{"id":…,"answer":…,"after_ms":…}` |

## Start a program with the answer

```bash
aos show notice "Deploy is ready" --button=go=Deploy --button=later=Later \
  --handler=./deploy.sh -- --env staging
# starts: ./deploy.sh --env staging go <notice id>
```

- Arguments: yours after `--`, then the answer, then the notice's ID. The same is
  in `AOS_ANSWER` and `AOS_ID`, and as JSON on stdin.
- It starts for `timeout` and `closed` too: check the answer in it.
- It runs where aos was called (inside WSL, not on Windows), without a shell, and
  its exit code becomes that of aos. Not together with `--json`.
- On Windows name the interpreter: `--handler=python -- deploy.py`.

In a Go program use `github.com/muthuishere/aos/show` (`show.Ask`), without cgo.
To tell and not ask, use `aos notify`; to point at something, `aos draw bubble`.
