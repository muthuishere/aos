// Run one script in a tab of EVERY connected browser profile that has the page open.
// input: {"tab": "github.com", "script": "document.title"}
// value: [{browser, profile, tab, url, value | error}]
const { tab, script } = input
const text = tab.toLowerCase()
const tabs = (await ops["browser-ext-tabs"]({}))
  .filter(t => t.url.toLowerCase().includes(text) || t.title.toLowerCase().includes(text))
const results = await pmap(tabs, async t => {
  const at = { browser: t.browser, profile: t.profile, tab: t.id, url: t.url }
  try {
    const r = await ops["browser-ext-exec"]({ args: [script], tab: t.id, instance: t.instance })
    return { ...at, value: r.value }
  } catch (e) {
    return { ...at, error: e.message }
  }
})
results
