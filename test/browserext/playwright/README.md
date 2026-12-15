# browser-ext, end to end with Playwright

The real `aos` and its bundled extension in a dummy Chromium profile, against
pages on 127.0.0.1 with a pretend login. **Playwright is the test harness only**:
it starts the browser, plays the person and checks what the pages show. aos does
not use it, and everything under test goes through the `aos browser-ext` command.

```bash
task e2e:browser-ext          # or, in this folder:
npm ci --ignore-scripts
npx playwright install --no-shell chromium
npx playwright test           # --headed to watch, -g "idle" for some
```

Needs Go and Node 20.11 or newer. `AOS_BROWSER_EXT_PROGRAM=<aos>` tests a built
binary instead of this checkout. No everyday browser, profile or account is
used; each spec file gets its own temp folder, aos config and server, removed at
the end.

| | |
|---|---|
| `scripts.spec.js` | values, promises, errors, the page's own world, reading and changing the DOM, several tabs, a strict policy, the pretend login |
| `listen.spec.js` | custom events, a real click, errors, unlisten, cleanup when the command, page or tab goes, `--follow` |
| `lifecycle.spec.js` | registration, the "Allow user scripts" switch, idle stop and start, a killed server, a browser restart |

## What differs from a person's setup

- The extension is loaded with `--load-extension`, not with Load unpacked.
- "Allow user scripts" is off at first, and nothing works around it: the test
  clicks the switch on `chrome://extensions`, in the dummy profile. No manual
  step is needed here. aos itself never clicks it; that stays with the person.

`../live_test.go` covers the same product without Playwright, also in installed
browsers such as Chrome and Brave.
