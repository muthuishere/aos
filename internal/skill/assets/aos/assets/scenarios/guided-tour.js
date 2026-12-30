// Explain an app to the person: one speech bubble per control, read aloud. Clicks nothing.
// input: {"app": "Calculator", "steps": [{"find": "7", "say": "These are the digits"}]}
// value: {shown, missing: [labels that were not on screen]}
const { app, steps } = input
const missing = []
try {
  for (const s of steps) {
    try {
      await ops["draw-bubble"]({ args: [s.say], app, find: s.find, detach: true })
    } catch (e) {
      missing.push(s.find)
      continue
    }
    await ops["say"]({ args: [s.say], "no-subtitle": true })
    await ops["draw-stop"]({})
  }
} finally {
  await ops["draw-stop"]({})
}
;({ shown: steps.length - missing.length, missing })
