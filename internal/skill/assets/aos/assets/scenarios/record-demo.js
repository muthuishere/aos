// Record a narrated demo of one app. ASK FIRST: which monitor, and may it be recorded?
// input: {"app": "Calculator", "monitor": 2, "out": "/tmp/demo.mp4",
//         "steps": [{"say": "I press seven", "click": "7"}, {"say": "and type", "type": "42"}]}
// value: what "aos capture video stop" reports: the files
const { app, monitor, out, steps } = input
await ops["launch"]({ args: [app], "or-focus": true, wait: true })
await ops["window-move"]({ args: [app], zone: "1:1", monitor })
await ops["capture-video-start"]({ args: ["smart"], monitor, out, max: "10m" })
let failed = null
try {
  for (const s of steps) {
    await ops["capture-video-mark"]({ args: [s.say] })
    await ops["say"]({ args: [s.say] })
    if (s.click) await ops["mouse-click"]({ app, find: s.click })
    if (s.type) await ops["key-type"]({ args: [s.type], app })
    await ops["wait"]({ args: ["1s"] })
  }
} catch (e) {
  failed = e.message
}
const video = await ops["capture-video-stop"]({}) // also after a failed step
;({ video, failed })
