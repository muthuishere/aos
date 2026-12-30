// Ask the person, and run a command only when they press Allow.
// input: {"command": ["docker", "image", "prune", "--force"], "title": "Agent wants to run this", "timeout": "60s"}
// value: {allowed: false, answer} or {allowed: true, exit, stdout, stderr}
const { command, title = "Agent wants to run this", timeout = "60s" } = input
let answer = "timeout"
try {
  const pressed = await ops["show-notice"]({
    args: [title, "--button=no=Block", "--button=yes=Allow once"],
    code: command.join(" "), warn: "no", "needs-all": "yes", timeout, json: true,
  })
  answer = pressed.answer
} catch (e) {
  answer = "no answer" // timeout, or the card was closed: never a yes
}
let result = { allowed: false, answer }
if (answer === "yes") {
  const r = await ops["exec-capture"]({ args: ["--", ...command] })
  result = { allowed: true, exit: r.exit, stdout: r.stdout, stderr: r.stderr }
}
result
