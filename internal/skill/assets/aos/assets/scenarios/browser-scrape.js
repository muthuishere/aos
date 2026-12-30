// Open pages in the background in the person's own signed-in browser and collect what a script returns.
// input: {"urls": ["https://example.com/a"], "script": "document.title", "waitFor": "main", "profile": "Work"}
// value: [{url, value | error}]. The tabs it opened are closed again.
const { urls, script, waitFor, profile } = input
const where = profile ? { profile } : {}
const results = await pmap(urls, async url => {
  let t
  try {
    t = await ops["browser-ext-open"]({ args: [url], ...where })
    const at = { tab: t.id, ...where }
    if (waitFor) await ops["browser-ext-exec"]({ recipe: "wait-for", input: JSON.stringify({ selector: waitFor }), ...at })
    const r = await ops["browser-ext-exec"]({ args: [script], ...at })
    return { url, value: r.value }
  } catch (e) {
    return { url, error: e.message }
  } finally {
    if (t) await ops["browser-ext-exec"]({ args: ["setTimeout(() => window.close(), 50); return true"], tab: t.id, ...where }).catch(() => null)
  }
}, { concurrency: 3 })
results
