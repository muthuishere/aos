// Run a long command, then tell the person how it ended: a notification, and the voice if wanted.
// input: {"command": ["npm", "test"], "name": "Tests", "speak": true}
// value: {exit, seconds, tail}
const { command, name = command[0], speak = false } = input
const r = await ops["exec-capture"]({ args: ["--", ...command] })
const tail = (r.stdout + r.stderr).trim().split("\n").slice(-3).join("\n")
const verdict = r.exit === 0 ? name + " finished" : name + " failed"
await ops["notify"]({ args: [verdict, tail.slice(0, 200)] })
if (speak) await ops["say"]({ args: [verdict] })
;({ exit: r.exit, seconds: Math.round(r.duration_ms / 1000), tail })
